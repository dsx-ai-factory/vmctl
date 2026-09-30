// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package testfs supplies the real VMD filesystem capability to device tests.
package testfs

import (
	"github.com/nvidia-dev/vmctl/internal/devicefs"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"os"
	"testing"
)

func New(t *testing.T) device.FileSystem {
	t.Helper()
	directory, err := os.MkdirTemp(t.TempDir(), "filesystem-")
	if err != nil {
		t.Fatal(err)
	}
	runtime, err := devicefs.Open(directory)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(); err != nil {
			t.Error(err)
		}
	})
	filesystem, err := runtime.FS()
	if err != nil {
		t.Fatal(err)
	}
	return filesystem
}
