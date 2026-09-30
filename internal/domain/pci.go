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
	for i, address := range addresses {
		if address == "" {
			continue
		}
		bus := 0
		for candidate := 1; candidate <= MaximumNativeDeviceAttachments; candidate++ {
			if address == fmt.Sprintf("0000:%02x:00.0", candidate) {
				bus = candidate
				break
			}
		}
		if bus == 0 {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI address is unsupported",
				Fields: []diagnostic.Field{{Label: "PCI address", Value: address}},
				Hint:   "use an address from 0000:01:00.0 through 0000:0d:00.0, or omit pci_address for automatic placement"}
		}
		if used[bus] {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "native PCI address is assigned more than once",
				Fields: []diagnostic.Field{{Label: "PCI address", Value: address}},
				Hint:   "choose a different pci_address for each device in the VM"}
		}
		used[bus], buses[i] = true, bus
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
