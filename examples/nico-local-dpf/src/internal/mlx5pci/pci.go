// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mlx5pci

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// Find identifies the real client function without relying on PCI slot order
// or adding a synthetic BlueField to sysfs. A DPU has exactly one client.
func Find(root string) (string, error) {
	failure := func(cause error) error {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable,
			Summary: "Expected exactly one mlx5 client PCI function",
			Fields:  []diagnostic.Field{{Label: "PCI directory", Value: root}}, Cause: cause}
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		return "", failure(err)
	}
	found := ""
	for _, entry := range entries {
		vendor, err := os.ReadFile(filepath.Join(root, entry.Name(), "vendor"))
		if err != nil {
			return "", failure(err)
		}
		if strings.TrimSpace(string(vendor)) != "0x15b3" {
			continue
		}
		device, err := os.ReadFile(filepath.Join(root, entry.Name(), "device"))
		if err != nil {
			return "", failure(err)
		}
		if strings.TrimSpace(string(device)) != "0xa2d6" {
			continue
		}
		if found != "" {
			return "", failure(nil)
		}
		found = entry.Name()
	}
	if found == "" {
		return "", failure(nil)
	}
	return found, nil
}
