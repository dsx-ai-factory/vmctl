// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestNativeSFAuxiliaryIndexIsNotSFNumber(t *testing.T) {
	root := t.TempDir()
	parent := filepath.Join(root, "devices", "pci0000:00", "0000:01:00.0")
	aux := filepath.Join(parent, "mlx5_core.sf.7")
	bus := filepath.Join(root, "bus", "auxiliary", "devices")
	for _, p := range []string{aux, bus} {
		if err := os.MkdirAll(p, 0755); err != nil {
			t.Fatal(err)
		}
	}
	for p, v := range map[string]string{filepath.Join(parent, "vendor"): "0x15b3\n", filepath.Join(parent, "device"): "0xa2d6\n", filepath.Join(aux, "sfnum"): "26\n"} {
		if err := os.WriteFile(p, []byte(v), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Symlink(aux, filepath.Join(bus, "mlx5_core.sf.7")); err != nil {
		t.Fatal(err)
	}
	got, err := nativeDevice(root, "mlx5_core.sf.7")
	if err != nil || !got {
		t.Fatalf("native SF with software number 26 and auxiliary index 7: got %v, %v", got, err)
	}
}
