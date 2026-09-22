// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"fmt"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func explicitNativePlacement(request StartRequest) bool {
	for _, d := range request.Devices {
		if d.PCIAddress != "" {
			return true
		}
	}
	return false
}

// Explicit native buses occupy root slots 0x10 and 0x11. Hotplug NIC ports
// follow them at 0x12 and 0x13 so firmware enumerates native buses first.
func validateExplicitNativeSlots(request StartRequest, isa string) error {
	reserved := map[string]bool{"0x10": true, "0x11": true}
	if supportsNetworkHotplugForHost(request, isa) {
		reserved["0x12"], reserved["0x13"] = true, true
	}
	conflict := func(address string) error {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI placement conflicts with a network device",
			Fields: []diagnostic.Field{{Label: "root PCI slot", Value: address}},
			Hint:   "reduce directly attached NICs or omit pci_address"}
	}
	if !supportsNetworkHotplugForHost(request, isa) {
		for i, nic := range request.NICs {
			if nic.Tap != "" && reserved[pciAddress(i)] {
				return conflict(pciAddress(i))
			}
		}
	}
	if request.AllowEgress && reserved[pciAddress(len(request.NICs))] {
		return conflict(pciAddress(len(request.NICs)))
	}
	if request.MaxNICSlots > 16 {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI placement has too many network slots",
			Fields: []diagnostic.Field{{Label: "network slots", Value: fmt.Sprint(request.MaxNICSlots)}},
			Hint:   "use at most 16 network slots"}
	}
	return nil
}
