// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package domain

import (
	"strings"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
)

// ValidateBootOrder preserves omission as the legacy policy. Explicit orders
// contain both supported sources exactly once; network protocols are separate.
func ValidateBootOrder(machine string, order []string) error {
	if order == nil || len(order) == 2 && (order[0] == BootNetwork && order[1] == BootDisk || order[0] == BootDisk && order[1] == BootNetwork) {
		return nil
	}
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "default boot order is invalid",
		Fields: []diagnostic.Field{{Label: "machine", Value: machine}, {Label: "boot order", Value: strings.Join(order, ", ")}},
		Hint:   "set boot_order to [network, disk] or [disk, network], or omit it to preserve the existing boot policy"}
}
