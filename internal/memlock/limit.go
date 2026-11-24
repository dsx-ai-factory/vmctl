// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

// Package memlock validates the optional per-user locked-memory allowance.
package memlock

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
)

// Parse accepts empty (inherit), infinity, or a positive whole KiB count using
// systemd's binary K/M/G/T suffixes. Canonical output is safe in unit files.
func Parse(value string) (string, uint64, error) {
	if value == "" {
		return "", 0, nil
	}
	if value == "infinity" {
		return value, 0, nil
	}
	invalid := func() error {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "locked-memory limit is invalid", Fields: []diagnostic.Field{{Label: "received limit", Value: value}}, Hint: "use a positive whole number with K, M, G, or T (for example 32G), infinity, or an empty value to leave configuration unchanged"}
	}
	if len(value) < 2 {
		return "", 0, invalid()
	}
	power := strings.IndexByte("KMGT", value[len(value)-1])
	if power < 0 {
		return "", 0, invalid()
	}
	digits := value[:len(value)-1]
	for _, c := range digits {
		if c < '0' || c > '9' {
			return "", 0, invalid()
		}
	}
	n, err := strconv.ParseUint(digits, 10, 64)
	if err != nil {
		return "", 0, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "locked-memory limit is invalid", Fields: []diagnostic.Field{{Label: "received limit", Value: value}}, Hint: "use a positive whole number with K, M, G, or T (for example 32G)", Cause: err}
	}
	shift := uint(10 * (power + 1))
	if n == 0 || n > uint64(1<<63-1)>>shift {
		return "", 0, invalid()
	}
	return fmt.Sprintf("%d%c", n, value[len(value)-1]), n << shift, nil
}

func ConfigPath(uid int) string { return fmt.Sprintf("/etc/vm/memlock/%d", uid) }
