// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"context"
	"encoding/binary"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
)

// PCISettings separates the requested next-reset configuration from the
// configuration currently implemented by the device.
type PCISettings struct {
	SRIOV bool   `json:"sriov_enabled"`
	VFs   uint16 `json:"num_vfs"`
}

func (p PCISettings) Functions() uint16 {
	if p.SRIOV {
		return p.VFs
	}
	return 0
}
func (p PCISettings) Word() uint64 {
	v := uint64(p.VFs)
	if p.SRIOV {
		v |= 1 << 32
	}
	return v
}
func PCIFromWord(v uint64) (PCISettings, bool) {
	p := PCISettings{SRIOV: v&(1<<32) != 0, VFs: uint16(v & 0xffff)}
	return p, v & ^uint64(1<<32|0xffff) == 0 && p.VFs <= limits.MaxVFs
}

type Configuration struct {
	Snapshot
	Saved     PCISettings `json:"saved"`
	Effective PCISettings `json:"effective"`
}

func (s *Store) Configuration(ctx context.Context) (Configuration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(ctx); err != nil {
		return Configuration{}, err
	}
	return s.configuration(), nil
}

func (s *Store) configuration() Configuration {
	saved := PCISettings{SRIOV: true, VFs: 2}
	if data, ok := s.state.NV[NVGlobalPCI]; ok {
		word := binary.BigEndian.Uint32(data[4:])
		saved = PCISettings{SRIOV: word>>31 != 0, VFs: uint16(word & 0xffff)}
	}
	return Configuration{Snapshot: s.state.Snapshot, Saved: saved, Effective: s.state.Effective}
}

// Activate applies saved PCI settings once per durable host reset token.
func (s *Store) Activate(ctx context.Context, token uint64) (Configuration, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := s.available(ctx); err != nil {
		return Configuration{}, err
	}
	if token == 0 {
		return Configuration{}, stateError("Device reset token is invalid", "", nil)
	}
	current := s.configuration()
	if s.state.Resets[token] {
		return current, nil
	}
	next := s.copyState()
	next.Resets[token] = true
	next.Effective = current.Saved
	if current.Effective != current.Saved {
		next.Generation++
	}
	if err := s.commit(next); err != nil {
		return Configuration{}, err
	}
	return s.configuration(), nil
}
