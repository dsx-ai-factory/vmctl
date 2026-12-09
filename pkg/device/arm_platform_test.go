// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package device

import "testing"

func TestArmPlatformDescriptor(t *testing.T) {
	for name, change := range map[string]func(*ArmPlatform){
		"invalid ACPI segment": func(a *ArmPlatform) { a.Name = "1SEG" },
		"invalid hardware ID":  func(a *ArmPlatform) { a.HID = "VMCTZ001" },
		"unaligned base":       func(a *ArmPlatform) { a.Base++ },
		"address overflow":     func(a *ArmPlatform) { a.Base = 0xfffff000 },
		"unequal regions":      func(a *ArmPlatform) { a.Regions = 3 },
		"reserved owner":       func(a *ArmPlatform) { a.Functions = []uint32{0x84000000} },
		"duplicate function":   func(a *ArmPlatform) { a.Functions = []uint32{0x82000001, 0x82000001} },
	} {
		t.Run(name, func(t *testing.T) {
			p := PCIInterface{PCI: PCIIdentity{VendorID: 1, DeviceID: 1}, BARs: []uint64{16384}, Platform: &ArmPlatform{Name: "VTS0", HID: "VMCT0001", Base: 0xb000000, Regions: 4}}
			if err := ValidatePort(p); err != nil {
				t.Fatal(err)
			}
			change(p.Platform)
			if err := ValidatePort(p); err == nil {
				t.Fatal("accepted invalid platform")
			}
		})
	}
}
