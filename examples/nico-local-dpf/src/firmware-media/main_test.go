// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestExtractBFCfgAndInstallIdempotently(t *testing.T) {
	raw := strings.Join([]string{
		"UPDATE_DPU_OS=yes",
		dpfHeader,
		"network:",
		"  config: disabled",
		"EOF",
		userHeader,
		"#cloud-config",
		"write_files: []",
		"EOF",
		"",
	}, "\n")
	device := filepath.Join(t.TempDir(), "config.raw")
	if err := os.WriteFile(device, append([]byte(raw), make([]byte, 512)...), 0o600); err != nil {
		t.Fatal(err)
	}
	root := t.TempDir()
	cleaned := 0
	cfg := config{mediaDevice: device, runtimeRoot: t.TempDir(), targetRoot: root, cloudInit: "unused"}
	clean := func() error { cleaned++; return nil }
	if err := run(cfg, clean); err != nil {
		t.Fatal(err)
	}
	if err := run(cfg, clean); err != nil {
		t.Fatal(err)
	}
	if cleaned != 1 {
		t.Fatalf("cloud-init clean count = %d, want 1", cleaned)
	}
	data, err := os.ReadFile(filepath.Join(root, "var/lib/cloud/seed/nocloud-net/user-data"))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "#cloud-config\nwrite_files: []\n" {
		t.Fatalf("user-data = %q", data)
	}
}

func TestFirmwareMediaRejectsDuplicatePayload(t *testing.T) {
	raw := dpfHeader + "\nnetwork:\n  config: disabled\nEOF\n" +
		dpfHeader + "\nnetwork:\n  config: disabled\nEOF\n" +
		userHeader + "\n#cloud-config\nEOF\n"
	device := filepath.Join(t.TempDir(), "config.raw")
	if err := os.WriteFile(device, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := extractBFCfg(device)
	if err == nil || !strings.Contains(err.Error(), "duplicated") {
		t.Fatalf("error = %v", err)
	}
}

func TestFirmwareMediaIgnoresUnrelatedMedium(t *testing.T) {
	device := filepath.Join(t.TempDir(), "config.raw")
	if err := os.WriteFile(device, []byte("ordinary config drive\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config{mediaDevice: device, targetRoot: t.TempDir(), cloudInit: "unused"}
	if err := run(cfg, func() error { t.Fatal("cloud-init was reset"); return nil }); err != nil {
		t.Fatal(err)
	}
}
