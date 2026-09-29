// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"fmt"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// NativePCIBuses reserves explicit endpoint addresses before assigning the
// remaining attachments in their supplied order. A nil result retains the
// legacy topology when no attachment requests an address.
func NativePCIBuses(addresses []string) ([]int, error) {
	buses := make([]int, len(addresses))
	used := make(map[int]bool)
	seen := make(map[string]bool)
	for i, address := range addresses {
		if address == "" {
			continue
		}
		bus := 0
		for candidate := 1; candidate <= MaximumNativeDeviceAttachments; candidate++ {
			if len(address) == 12 && address[:11] == fmt.Sprintf("0000:%02x:00.", candidate) && address[11] >= '0' && address[11] <= '7' {
				bus = candidate
				break
			}
		}
		if bus == 0 {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI address is unsupported",
				Fields: []diagnostic.Field{{Label: "PCI address", Value: address}},
				Hint:   "use an address from 0000:01:00.0 through 0000:0d:00.7 with function zero present on each bus, or omit pci_address for automatic placement"}
		}
		if seen[address] {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI address is assigned more than once",
				Fields: []diagnostic.Field{{Label: "PCI address", Value: address}},
				Hint:   "choose a different pci_address for each device in the VM"}
		}
		seen[address] = true
		used[bus], buses[i] = true, bus
	}
	for bus := 1; bus <= MaximumNativeDeviceAttachments; bus++ {
		if used[bus] && !seen[fmt.Sprintf("0000:%02x:00.0", bus)] {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI function zero is missing",
				Fields: []diagnostic.Field{{Label: "PCI address", Value: fmt.Sprintf("0000:%02x:00.0", bus)}},
				Hint:   "assign function zero explicitly before using other functions on the same bus"}
		}
	}
	if len(used) == 0 {
		return nil, nil
	}
	next := 1
	for i := range buses {
		if buses[i] != 0 {
			continue
		}
		for used[next] {
			next++
		}
		if next > MaximumNativeDeviceAttachments {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI address capacity is exhausted",
				Hint: "reduce native device attachments to at most 13 per VM"}
		}
		buses[i], used[next] = next, true
	}
	return buses, nil
}
