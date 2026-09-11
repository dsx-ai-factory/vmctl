// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package installermedia

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompletionTracksOperationNotOSVersion(t *testing.T) {
	root := t.TempDir()
	efi, disk := filepath.Join(root, "installer.efi"), filepath.Join(root, "disk.img")
	if err := os.WriteFile(efi, fixtureEFI(t), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := CreateTemplate(efi, disk); err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("a", 32)
	if done, err := Installed(disk, id); err != nil || done {
		t.Fatalf("before installation: %t, %v", done, err)
	}
	if err := MarkInstalled(disk, id); err != nil {
		t.Fatal(err)
	}
	if done, err := Installed(disk, id); err != nil || !done {
		t.Fatalf("completed operation: %t, %v", done, err)
	}
	if done, err := Installed(disk, strings.Repeat("b", 32)); err != nil || done {
		t.Fatalf("different operation: %t, %v", done, err)
	}
	if err := MarkInstalled(disk, ""); err == nil {
		t.Fatal("accepted missing operation ID")
	}
}
