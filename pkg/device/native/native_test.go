// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package native_test

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/clients/godevice"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

func TestSharedLibraryExportsCoreABI(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("native devices require Linux")
	}
	directory := t.TempDir()
	source, err := filepath.Abs("testdata/model")
	if err != nil {
		t.Fatal(err)
	}
	library := filepath.Join(directory, "device.so")
	if err := godevice.Build(t.Context(), source, library); err != nil {
		t.Fatal(err)
	}
	driver := filepath.Join(directory, "driver")
	if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "compile native ABI test", Executable: "cc", Arguments: []string{"-Wall", "-Wextra", "-Werror", "-o", driver, "testdata/check.c", "-ldl"}, CaptureOutput: true}); err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(directory, "launch.json")
	if err := os.WriteFile(config, []byte(`{"port":"test","peers":[]}`), 0600); err != nil {
		t.Fatal(err)
	}
	copyPath := filepath.Join(directory, "second.so")
	data, err := os.ReadFile(library)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(copyPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	for _, second := range []string{library, copyPath} {
		t.Run(filepath.Base(second), func(t *testing.T) {
			if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "exercise native ABI", Executable: driver, Arguments: []string{library, second, config}, CaptureOutput: true}); err != nil {
				t.Fatal(err)
			}
		})
	}
}
