// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestBoardInventoryAliasContainsOnlyFactoryMAC(t *testing.T) {
	root := t.TempDir()
	if err := createMSTDevice(root, "02:00:00:01:00:02"); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(root)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].Name() != "mt41692_pciconf0" {
		t.Fatalf("entries=%v", entries)
	}
	data, err := os.ReadFile(filepath.Join(root, entries[0].Name()))
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "02:00:00:01:00:02\n" {
		t.Fatalf("inventory=%q", data)
	}
	if err := createMSTDevice(root, "00:11:22:33:44:55:66:77"); err == nil || err.Error() != "DPU factory MAC is invalid" {
		t.Fatalf("err=%v", err)
	}
}
