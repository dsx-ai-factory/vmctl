// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package memlock

import (
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"golang.org/x/sys/unix"
	"strconv"
)

// CurrentLimit returns the soft limit inherited by a child QEMU process.
func CurrentLimit() (uint64, error) {
	var limit unix.Rlimit
	if err := unix.Getrlimit(unix.RLIMIT_MEMLOCK, &limit); err != nil {
		return 0, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "locked-memory limit cannot be read", Cause: err}
	}
	return limit.Cur, nil
}

// CheckGuestMemory checks the minimum VFIO allowance. Mapping overhead can
// require more than guest RAM; this check does not reserve locked memory.
func CheckGuestMemory(memoryMiB int, limit uint64) error {
	if memoryMiB > 0 && uint64(memoryMiB) <= limit>>20 {
		return nil
	}
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "locked-memory limit cannot cover passthrough guest RAM", Fields: []diagnostic.Field{{Label: "guest RAM MiB", Value: strconv.Itoa(memoryMiB)}, {Label: "locked-memory limit bytes", Value: strconv.FormatUint(limit, 10)}}, Hint: "use vm host setup --memlock to configure an allowance above guest RAM, activate the user-manager limit, and rerun vm setup"}
}
