// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

// Package vmm defines the portable build identity shared by project and stack pins.
package vmm

import (
	"regexp"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
)

var buildID = regexp.MustCompile(`^[0-9a-f]{64}$`)

// ValidateBuildID checks the canonical form without looking up a host artifact.
func ValidateBuildID(id string) error {
	if !buildID.MatchString(id) {
		return &diagnostic.Error{
			Code:    diagnostic.CodeInvalidInput,
			Summary: "VMM build ID must contain exactly 64 lowercase hexadecimal characters",
		}
	}
	return nil
}
