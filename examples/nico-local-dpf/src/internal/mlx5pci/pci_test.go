// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mlx5pci

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func TestDiscoveryUsesNativeIdentityAndRejectsAmbiguity(t *testing.T) {
	root := t.TempDir()
	if _, err := Find(root); err == nil || err.Error() != "Expected exactly one mlx5 client PCI function\n  PCI directory: "+root {
		t.Fatalf("missing device diagnostic: %v", err)
	}
	for _, name := range []string{"0000:00:09.0", "0000:01:00.0"} {
		path := filepath.Join(root, name)
		if err := os.Mkdir(path, 0755); err != nil {
			t.Fatal(err)
		}
		for key, value := range map[string]string{"vendor": "0x15b3\n", "device": "0xa2d6\n"} {
			if err := os.WriteFile(filepath.Join(path, key), []byte(value), 0600); err != nil {
				t.Fatal(err)
			}
		}
		got, err := Find(root)
		if name == "0000:00:09.0" && (err != nil || got != name) {
			t.Fatalf("got %q: %v", got, err)
		}
		if name == "0000:01:00.0" && err == nil {
			t.Fatal("duplicate device accepted")
		}
	}
	if _, err := Find(filepath.Join(root, "missing")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal(err)
	}
}
