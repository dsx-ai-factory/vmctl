// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io/fs"
	"strconv"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

// BootParameters are shared host-provided settings, immutable for an attachment
// lifetime. Presence bits distinguish an explicit migration from a default.
type BootParameters struct {
	PCI                       PCISettings
	Mode                      Mode
	MAC                       [6]byte
	VFsSet, SRIOVSet, ModeSet bool
}

func ParseBootParameters(parameter func(string) (string, bool)) (BootParameters, error) {
	p := BootParameters{PCI: PCISettings{SRIOV: true, VFs: 2}, Mode: ZeroTrust}
	if value, ok := parameter("num_vfs"); ok {
		p.VFsSet = true
		n, err := strconv.ParseUint(value, 10, 16)
		if err != nil || n > limits.MaxVFs {
			return p, invalidBootParameter("num_vfs", value, "an integer from 0 through 32", err)
		}
		p.PCI.VFs = uint16(n)
	}
	if value, ok := parameter("sriov_enabled"); ok {
		p.SRIOVSet = true
		if value != "true" && value != "false" {
			return p, invalidBootParameter("sriov_enabled", value, "true or false", nil)
		}
		p.PCI.SRIOV = value == "true"
	}
	if value, ok := parameter("privilege_mode"); ok {
		p.ModeSet = true
		switch value {
		case "zero-trust":
			p.Mode = ZeroTrust
		case "trusted-host":
			p.Mode = TrustedHost
		default:
			return p, invalidBootParameter("privilege_mode", value, "zero-trust or trusted-host", nil)
		}
	}
	if value, ok := parameter("mac"); ok {
		var err error
		p.MAC, err = ParseFactoryMAC(value)
		if err != nil {
			return p, err
		}
	}
	return p, nil
}

func invalidBootParameter(name, value, expected string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 boot parameter is invalid",
		Fields: []diagnostic.Field{{Label: "parameter", Value: name}, {Label: "actual value", Value: value}, {Label: "expected value", Value: expected}},
		Hint:   "set devices.<name>.parameters." + name + " to " + expected, Cause: cause}
}

// LoadBootConfiguration resolves identity and settings locally, without any
// firmware peer. Serialized initialization preserves one generated identity
// even if host and DPU start concurrently. Later firmware writers cannot change
// parameter-owned settings. vmctl stops every attachment before changing them.
func LoadBootConfiguration(ctx context.Context, filesystem device.FileSystem, p BootParameters) (Configuration, error) {
	var result Configuration
	if p.PCI.VFs > limits.MaxVFs {
		return result, invalidBootParameter("num_vfs", strconv.Itoa(int(p.PCI.VFs)), "an integer from 0 through 32", nil)
	}
	if !p.Mode.Valid() {
		return result, invalidBootParameter("privilege_mode", strconv.FormatUint(uint64(p.Mode), 10), "zero-trust or trusted-host", nil)
	}
	if p.MAC != ([6]byte{}) && !ValidFactoryMAC(p.MAC) {
		return result, invalidBootParameter("mac", fmt.Sprintf("%x", p.MAC), "a unicast base MAC with 256 consecutive unicast addresses", nil)
	}
	locked, ok := filesystem.(device.LockedFileSystem)
	if !ok {
		return result, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "mlx5 boot configuration requires shared filesystem locking"}
	}
	err := locked.WithLock(ctx, "boot.lock", func() (resultErr error) {
		if _, err := fs.Stat(filesystem, StateFile); errors.Is(err, fs.ErrNotExist) {
			if err := InitializeMAC(ctx, filesystem, p.Mode, p.MAC); err != nil {
				return err
			}
		} else if err != nil {
			return stateError("Cannot inspect device firmware state", StateFile, err)
		}
		s, err := Open(ctx, filesystem)
		if err != nil {
			return err
		}
		defer func() { resultErr = errors.Join(resultErr, s.Close()) }()
		if err := s.configureBoot(ctx, p); err != nil {
			return err
		}
		result, err = s.Configuration(ctx)
		return err
	})
	return result, err
}

func (s *Store) configureBoot(ctx context.Context, p BootParameters) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(ctx); err != nil {
		return err
	}
	c := s.configuration()
	if !s.state.ParameterControlled {
		for _, setting := range []struct {
			name, saved, requested string
			explicit               bool
		}{
			{"num_vfs", strconv.Itoa(int(c.Saved.VFs)), strconv.Itoa(int(p.PCI.VFs)), p.VFsSet},
			{"sriov_enabled", strconv.FormatBool(c.Saved.SRIOV), strconv.FormatBool(p.PCI.SRIOV), p.SRIOVSet},
			{"privilege_mode", c.Mode.String(), p.Mode.String(), p.ModeSet},
		} {
			if setting.saved != setting.requested && !setting.explicit {
				return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "mlx5 saved settings require explicit parameter migration",
					Fields: []diagnostic.Field{{Label: "parameter", Value: setting.name}, {Label: "saved value", Value: setting.saved}, {Label: "default value", Value: setting.requested}},
					Hint:   "set devices.<name>.parameters." + setting.name + " to " + strconv.Quote(setting.saved) + " to preserve the saved setting"}
			}
		}
	}
	mac := c.BaseMAC
	if p.MAC != ([6]byte{}) {
		mac = p.MAC
	}
	if s.state.ParameterControlled && c.Saved == p.PCI && c.Effective == p.PCI && c.Mode == p.Mode && mac == c.BaseMAC {
		return nil
	}
	if s.state.Generation >= 1<<63-1 {
		return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "Device configuration generation is exhausted"}
	}
	next := s.copyState()
	next.Version, next.ParameterControlled = 4, true
	next.BaseMAC, next.Mode, next.Effective = mac, p.Mode, p.PCI
	data := make([]byte, 12)
	binary.BigEndian.PutUint32(data, 1<<31)
	word := uint32(p.PCI.VFs)
	if p.PCI.SRIOV {
		word |= 1 << 31
	}
	binary.BigEndian.PutUint32(data[4:], word)
	next.NV[NVGlobalPCI] = data
	next.Generation++
	clear(next.Resets)
	return s.commit(next)
}
