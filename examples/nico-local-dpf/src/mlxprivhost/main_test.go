// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestRunRecordsZeroTrustMode(t *testing.T) {
	directory := t.TempDir()
	args := []string{"-d", "/dev/mst/mt41692_pciconf0", "r", "--disable_rshim", "--disable_tracer", "--disable_counter_rd", "--disable_port_owner"}
	if err := run(args, func(string) string { return directory }); err != nil {
		t.Fatalf("run() error = %v", err)
	}
	contents, err := os.ReadFile(filepath.Join(directory, "privilege-mode"))
	if err != nil {
		t.Fatalf("read privilege mode: %v", err)
	}
	if string(contents) != "zero-trust\n" {
		t.Fatalf("privilege mode = %q", contents)
	}
}
