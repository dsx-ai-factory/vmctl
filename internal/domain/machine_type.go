// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package domain

import "strings"

func IsQ35(machineType string) bool {
	name, _, _ := strings.Cut(machineType, ",")
	return name == "" || name == "q35" || strings.HasPrefix(name, "pc-q35-")
}

// MachineTypeMatches treats a desired alias as the already-pinned family,
// without concealing explicit requests for a different hardware version.
func MachineTypeMatches(desired, saved, arch string) bool {
	if desired == saved {
		return true
	}
	want, options, _ := strings.Cut(desired, ",")
	actual, actualOptions, _ := strings.Cut(saved, ",")
	if options != actualOptions {
		return false
	}
	if want == "" {
		if arch == "aarch64" || arch == "arm64" {
			want = "virt"
		} else {
			want = "q35"
		}
	}
	return want == "q35" && strings.HasPrefix(actual, "pc-q35-") || want == "virt" && strings.HasPrefix(actual, "virt-")
}
