// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestQueryConfiguredCPUModeThroughMSTAlias(t *testing.T) {
	for _, mode := range []struct{ value, want string }{
		{"1", "EMBEDDED_CPU(1)"}, {"0", "SEPARATED_HOST(0)"},
	} {
		t.Run(mode.value, func(t *testing.T) {
			directory := t.TempDir()
			getenv := func(name string) string {
				if name == "NICO_LOCAL_HARDWARE_STATE_DIR" {
					return directory
				}
				return ""
			}
			output, err := os.CreateTemp(t.TempDir(), "query")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := output.Close(); err != nil {
					t.Error(err)
				}
			})
			if err := run([]string{"-d", "0000:03:00.0", "-y", "--with_default", "set", "INTERNAL_CPU_MODEL=" + mode.value}, output, getenv); err != nil {
				t.Fatal(err)
			}
			statePath := filepath.Join(directory, "nvconfig", "0000_03_00_0")
			before, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if err := run([]string{"-d", "/dev/mst/mt41692_pciconf0", "q", "INTERNAL_CPU_MODEL"}, output, getenv); err != nil {
				t.Fatalf("node-problem-detector query failed: %v", err)
			}
			actual, err := os.ReadFile(output.Name())
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(actual), "INTERNAL_CPU_MODEL "+mode.want) {
				t.Fatalf("query did not report configured firmware state: %q", actual)
			}
			after, err := os.ReadFile(statePath)
			if err != nil {
				t.Fatal(err)
			}
			if string(before) != string(after) {
				t.Fatal("query modified firmware state")
			}
		})
	}
}

func TestQueryDoesNotInventUnconfiguredMode(t *testing.T) {
	directory := t.TempDir()
	getenv := func(string) string { return directory }
	output, err := os.CreateTemp(t.TempDir(), "query")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := output.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := run([]string{"-d", "/dev/mst/mt41692_pciconf0", "q", "INTERNAL_CPU_MODEL"}, output, getenv); err == nil {
		t.Fatal("unconfigured firmware query should fail")
	}
	if err := run([]string{"-d", "0000:03:00.0", "-y", "set", "INTERNAL_CPU_MODEL=9"}, output, getenv); err != nil {
		t.Fatal(err)
	}
	if err := run([]string{"-d", "/dev/mst/mt41692_pciconf0", "q", "INTERNAL_CPU_MODEL"}, output, getenv); err == nil {
		t.Fatal("unknown firmware mode should fail")
	}
}
