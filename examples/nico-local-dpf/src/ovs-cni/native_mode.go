// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"errors"
	"os"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

func nativeCanaryMode() (bool, error) { return nativeMarkerMode("/etc/nico-local-doca-on") }

func nativeMarkerMode(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, failure(diagnostic.CodeUnavailable, "Cannot inspect native CNI marker", err)
	}
	if !info.Mode().IsRegular() {
		return false, failure(diagnostic.CodeInvalidInput, "Native CNI marker must be a regular file", nil)
	}
	return true, nil
}
