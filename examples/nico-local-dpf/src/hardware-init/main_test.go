// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeUplinksRequired(t *testing.T) {
	for _, tc := range []struct{ name, first, second, want string }{
		{"native", "mlx5_core", "mlx5_core", ""},
		{"missing first", "", "mlx5_core", "p0"},
		{"missing second", "mlx5_core", "", "p1"},
		{"legacy virtio", "virtio_net", "mlx5_core", "actual driver: virtio_net"},
		{"foreign second", "mlx5_core", "virtio_net", "actual driver: virtio_net"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for i, driver := range []string{tc.first, tc.second} {
				if driver == "" {
					continue
				}
				name := []string{"p0", "p1"}[i]
				device := filepath.Join(root, name, "device")
				target := filepath.Join(root, "drivers", driver)
				for _, path := range []string{device, target} {
					if err := os.MkdirAll(path, 0755); err != nil {
						t.Fatal(err)
					}
				}
				if err := os.Symlink(target, filepath.Join(device, "driver")); err != nil {
					t.Fatal(err)
				}
			}
			err := run(root)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("error=%v, want %q", err, tc.want)
			}
			if strings.HasPrefix(tc.want, "actual driver:") {
				name := "p0"
				if tc.second == "virtio_net" {
					name = "p1"
				}
				want := fmt.Sprintf("DPU uplink must use the native mlx5 driver\n  interface: %s\n  actual driver: virtio_net\n  system error: expected mlx5_core", name)
				if err.Error() != want {
					t.Fatalf("error=%q want %q", err.Error(), want)
				}
			}
			if (tc.first == "" || tc.second == "") && !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("missing cause: %v", err)
			}
		})
	}
}
