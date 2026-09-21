// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package nativeqemu owns installation and discovery of the managed native runtime.
package nativeqemu

import (
	"errors"
	"os"
	"path/filepath"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const Root = "/usr/local/lib/vm/qemu"

// Resolve uses the managed installation when present. Otherwise the existing
// daemon PATH workflow remains available for custom frontend development.
func Resolve(executable string) (string, error) { return resolve(Root, executable) }

func resolve(root, executable string) (string, error) {
	current := filepath.Join(root, "current")
	if _, err := os.Lstat(current); errors.Is(err, os.ErrNotExist) {
		return executable, nil
	} else if err != nil {
		return "", installError("native QEMU installation could not be inspected", current, err)
	}
	path := filepath.Join(current, "bin", executable)
	info, err := os.Stat(path)
	if err != nil {
		return "", installError("native QEMU executable is unavailable", path, err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return "", installError("native QEMU executable is not runnable", path, nil)
	}
	return path, nil
}

func installError(summary, path string, cause error) error {
	code := diagnostic.CodeUnavailable
	if errors.Is(cause, os.ErrPermission) {
		code = diagnostic.CodePermission
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "expected path", Value: path}}, Hint: "rerun 'sudo vm host setup --apply --native-devices'", Cause: cause}
}
