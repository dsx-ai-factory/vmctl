// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package native_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/clients/godevice"
	"github.com/nvidia-dev/vmctl/internal/devicecore"
	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

func TestSharedLibraryFilesystemPersistsAcrossAttachments(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("native devices require Linux")
	}
	directory := t.TempDir()
	source, err := filepath.Abs("testdata/filesystem")
	if err != nil {
		t.Fatal(err)
	}
	library := filepath.Join(directory, "device.so")
	if err := godevice.Build(t.Context(), source, library); err != nil {
		t.Fatal(err)
	}
	driver := filepath.Join(directory, "driver")
	if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "compile filesystem ABI test", Executable: "cc", Arguments: []string{"-Wall", "-Wextra", "-Werror", "-o", driver, "testdata/filesystem-check.c", "-ldl"}, CaptureOutput: true}); err != nil {
		t.Fatal(err)
	}
	args := []string{library}
	first, second := filepath.Join(directory, "first"), filepath.Join(directory, "second")
	for _, root := range []string{first, second} {
		if err := os.Mkdir(root, 0700); err != nil {
			t.Fatal(err)
		}
	}
	for i, root := range []string{first, first, second} {
		port := []string{"host", "dpu", "host"}[i]
		config := devicecore.Configuration{Configuration: transport.Configuration{Port: port}, Filesystem: root}
		data, err := json.Marshal(config)
		if err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(directory, []string{"host.json", "dpu.json", "other.json"}[i])
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		args = append(args, path)
	}
	if err := subprocess.Run(t.Context(), subprocess.Spec{Operation: "exercise filesystem ABI", Executable: driver, Arguments: args, CaptureOutput: true}); err != nil {
		t.Fatal(err)
	}
}
