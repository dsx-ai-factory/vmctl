// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: MIT
package main

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/NVIDIA/vmctl/pkg/device"
	"github.com/NVIDIA/vmctl/pkg/device/native"
	"log"
	"os"
)

// The replacement changes only this decoder behavior, preserving the descriptor.
const canRestore = false

type state struct{ Value uint64 }

func (*state) Freeze(context.Context) error          { return nil }
func (m *state) Serialize() (json.RawMessage, error) { return json.Marshal(m) }
func (m *state) Deserialize(data json.RawMessage) error {
	if !canRestore {
		return errors.New("fixture old decoder rejects saved state")
	}
	return json.Unmarshal(data, m)
}
func (*state) Resume(context.Context) error { return nil }
func setup(s *native.Setup) error {
	m := &state{}
	if err := s.PCI(device.PCIIdentity{VendorID: 0x1b36, DeviceID: 0x1020, ClassID: 0xff00}); err != nil {
		return err
	}
	if err := s.MSIX(2, func() uint64 { return 0 }); err != nil {
		return err
	}
	if err := s.BAR(4096, func(uint64, uint32) uint64 { return m.Value }, func(_ uint64, v uint64, _ uint32) { m.Value = v }); err != nil {
		return err
	}
	if err := s.OnReset(func() { m.Value = 0 }); err != nil {
		return err
	}
	if err := s.Checkpoint(m); err != nil {
		return err
	}
	return s.Attach()
}
func init() {
	if err := native.RegisterSetup("checkpoint-image", []string{"host"}, setup); err != nil {
		log.Fatal(err)
	}
}
func main() {
	if err := native.WriteDescriptor(os.Stdout); err != nil {
		log.Fatal(err)
	}
}
