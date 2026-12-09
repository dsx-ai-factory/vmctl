// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package main

import (
	"context"
	"encoding/json"
	"log"
	"os"

	"github.com/NVIDIA/vmctl/pkg/device"
	"github.com/NVIDIA/vmctl/pkg/device/native"
)

type checkpoint struct{}

func (checkpoint) Freeze(context.Context) error        { return nil }
func (checkpoint) Serialize() (json.RawMessage, error) { return json.RawMessage("null"), nil }
func (checkpoint) Deserialize(json.RawMessage) error   { return nil }
func (checkpoint) Resume(context.Context) error        { return nil }

func setup(s *native.Setup) error {
	if err := s.PCI(device.PCIIdentity{VendorID: 0x1234, DeviceID: 0x11f0}); err != nil {
		return err
	}
	var last uint64
	if err := s.BAR(16384, func(uint64, uint32) uint64 { return last }, nil); err != nil {
		return err
	}
	platform := device.ArmPlatform{Name: "VTS0", HID: "VMCT0001", Base: 0xb000000, Regions: 4, Functions: []uint32{}}
	var smc func(uint32, [7]uint64) [4]uint64
	if s.Port() == "test" {
		if err := s.Checkpoint(checkpoint{}); err != nil {
			return err
		}
		platform.Functions = []uint32{0x82000014}
		smc = func(id uint32, args [7]uint64) [4]uint64 {
			last = args[6]
			return [4]uint64{uint64(id), args[0], args[3], last}
		}
	}
	if err := s.ArmPlatform(platform, smc); err != nil {
		return err
	}
	if err := s.OnReset(func() { last = 0 }); err != nil {
		return err
	}
	return s.Attach()
}

func init() {
	if err := native.RegisterSetup("arm-platform-test", []string{"test", "peer"}, setup); err != nil {
		log.Fatal(err)
	}
}

func main() {
	if err := native.WriteDescriptor(os.Stdout); err != nil {
		log.Fatal(err)
	}
}
