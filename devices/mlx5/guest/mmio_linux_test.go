// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux && cgo

package guest

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
)

func TestMMIOMappingByteOrderAndExclusiveAccess(t *testing.T) {
	path := filepath.Join(t.TempDir(), "resource1")
	data := make([]byte, control.BARSize)
	binary.LittleEndian.PutUint64(data, control.Signature)
	if err := os.WriteFile(path, data, 0600); err != nil {
		t.Fatal(err)
	}
	bar, err := OpenBAR(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := bar.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := OpenBAR(path); err == nil {
		t.Fatal("concurrent mailbox owner accepted")
	}
	if got, err := bar.Read(control.Identity); err != nil || got != control.Signature {
		t.Fatalf("identity: %x %v", got, err)
	}
	if err := bar.Write(control.Input, 0x8877665544332211); err != nil {
		t.Fatal(err)
	}
	updated, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if updated[control.Input] != 0x11 || updated[control.Input+7] != 0x88 {
		t.Fatal("MMIO byte order")
	}
	for _, offset := range []uint64{1, control.BARSize, ^uint64(0)} {
		if err := bar.Write(offset, 0); err == nil || err.Error() != "Device control BAR access is unaligned, outside the mapping, or closed" {
			t.Fatalf("bad write: %v", err)
		}
	}
	if err := bar.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := bar.Read(0); err == nil {
		t.Fatal("closed mapping accepted")
	}
	reopened, err := OpenBAR(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := reopened.Close(); err != nil {
		t.Fatal(err)
	}
}
