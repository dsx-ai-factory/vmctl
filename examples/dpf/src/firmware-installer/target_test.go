// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestTargetGuard(t *testing.T) {
	for _, tc := range []struct{ name, target, readonly, mount, holder, want string }{
		{name: "unmounted whole disk", target: "vda"},
		{name: "partition", target: "vda1", want: "installation target must be a whole virtio disk"},
		{name: "read only", target: "vda", readonly: "1", want: "installation target is read-only"},
		{name: "mounted disk", target: "vda", mount: "30 1 252:0 / / rw - ext4 /dev/vda rw", want: "installation target or a partition is mounted"},
		{name: "mounted partition", target: "vda", mount: "30 1 252:1 / / rw - ext4 /dev/vda1 rw", want: "installation target or a partition is mounted"},
		{name: "active mapping", target: "vda", holder: "vda1", want: "installation target has active block-device users"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			for name, dev := range map[string]string{"vda": "252:0", "vda1": "252:1"} {
				if err := os.MkdirAll(filepath.Join(root, name, "holders"), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, name, "dev"), []byte(dev), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			ro := tc.readonly
			if ro == "" {
				ro = "0"
			}
			if err := os.WriteFile(filepath.Join(root, "vda", "ro"), []byte(ro), 0o600); err != nil {
				t.Fatal(err)
			}
			if tc.holder != "" {
				if err := os.WriteFile(filepath.Join(root, tc.holder, "holders", "dm-0"), nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			err := validateBlockTarget(tc.target, root, tc.mount)
			if tc.want == "" {
				if err != nil {
					t.Fatal(err)
				}
			} else if err == nil || err.Error() != tc.want {
				t.Fatalf("error = %v; want %q", err, tc.want)
			}
		})
	}
}
