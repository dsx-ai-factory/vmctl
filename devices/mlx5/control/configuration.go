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
	BaseMAC [6]byte `json:"base_mac,omitzero"`
	Snapshot
	DeviceID  uint32      `json:"device_id"`
	Serial    string      `json:"serial"`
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
	return Configuration{BaseMAC: s.state.BaseMAC, DeviceID: s.state.DeviceID, Serial: s.state.Serial, Snapshot: s.state.Snapshot, Saved: saved, Effective: s.state.Effective}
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
	if s.state.ParameterControlled {
		return s.configuration(), nil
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

// MAC reserves one stable address per host function and a separate DPU client.
// The random device prefix is persisted before any client becomes ready.
func (c Configuration) MAC(function byte) [6]byte {
	if c.BaseMAC == ([6]byte{}) {
		return [6]byte{2, byte(c.DeviceID >> 24), byte((c.DeviceID >> 16) & 0xff), byte((c.DeviceID >> 8) & 0xff), byte(c.DeviceID & 0xff), function}
	}
	mac := c.BaseMAC
	carry := uint16(function)
	for i := len(mac) - 1; i >= 0; i-- {
		carry += uint16(mac[i])
		mac[i] = byte(carry & 255)
		carry >>= 8
	}
	return mac
}
