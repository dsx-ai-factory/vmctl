// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package device

import "regexp"

// ArmPlatform exposes a fixed alias of BAR0 through an ACPI companion device.
// Regions divides that BAR into equal, consecutive ACPI memory resources.
type ArmPlatform struct {
	Name    string `json:"name"`
	HID     string `json:"hid"`
	Base    uint32 `json:"base"`
	Regions uint8  `json:"regions"`
	// PlatformBus places the companion directly on Linux's platform bus.
	PlatformBus bool     `json:"platform_bus,omitempty"`
	Functions   []uint32 `json:"functions,omitempty"`
}

var platformName = regexp.MustCompile("^[A-Z][A-Z0-9_]{3}$")
var platformHID = regexp.MustCompile("^([A-Z]{3}|[A-Z0-9]{4})[0-9A-F]{4}$")

func validateArmPlatform(p PCIInterface) error {
	a := p.Platform
	if a == nil {
		return nil
	}
	if !platformName.MatchString(a.Name) || !platformHID.MatchString(a.HID) {
		return invalid("Arm platform requires a four-character ACPI name and a PNP or ACPI hardware ID")
	}
	if len(p.BARs) == 0 || a.Regions == 0 || a.Regions > 16 || p.BARs[0]%uint64(a.Regions) != 0 || p.BARs[0]/uint64(a.Regions) < 4096 || a.Base%4096 != 0 || uint64(a.Base)+p.BARs[0] > 1<<32 {
		return invalid("Arm platform requires aligned 32-bit MMIO and one to sixteen equal BAR0 regions of at least 4 KiB")
	}
	if p.SRIOV != nil || p.USBEndpoint {
		return invalid("Arm platform requires a dedicated PCI function")
	}
	if len(a.Functions) > 8 {
		return invalid("Arm platform supports at most eight firmware functions")
	}
	seen := map[uint32]bool{}
	for _, id := range a.Functions {
		// SMCCC SiP and OEM service ranges only. Architectural calls remain with KVM.
		owner := (id >> 24) & 0x3f
		if (owner != 2 && owner != 3) || id&0x00ff0000 != 0 || seen[id] {
			return invalid("Arm platform requires distinct SiP or OEM firmware function IDs")
		}
		seen[id] = true
	}
	return nil
}
