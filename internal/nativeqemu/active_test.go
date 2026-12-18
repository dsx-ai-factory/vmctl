// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package nativeqemu

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"golang.org/x/sys/unix"
)

func TestActiveVMMBuildIsPrivateAtomicAndScopedToStateDirectory(t *testing.T) {
	dir, other := filepath.Join(t.TempDir(), "new", "state"), t.TempDir()
	first, second := strings.Repeat("a", 64), strings.Repeat("b", 64)
	check := func(stateDir, want string) {
		t.Helper()
		if got, err := ActiveBuildID(stateDir); err != nil || got != want {
			t.Fatalf("active build in %s = %q, %v, want %q", stateDir, got, err, want)
		}
	}
	check(dir, "")
	if err := SetActiveBuildID(dir, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("read or reset initialized an unused state directory: %v", err)
	}
	if err := SetActiveBuildID(dir, first); err != nil {
		t.Fatal(err)
	}
	check(dir, first)
	check(other, "")
	if err := SetActiveBuildID(dir, "main"); !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) {
		t.Fatalf("accepted invalid selection: %v", err)
	}
	check(dir, first)
	previous, err := os.Open(filepath.Join(dir, activeFile))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := previous.Close(); err != nil {
			t.Error(err)
		}
	})
	info, err := previous.Stat()
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode() != 0600 {
		t.Fatalf("selection mode = %v, want 0600", info.Mode())
	}
	if err := SetActiveBuildID(dir, second); err != nil {
		t.Fatal(err)
	}
	check(dir, second)
	data, err := io.ReadAll(previous)
	if err != nil || string(data) != first+"\n" {
		t.Fatalf("concurrent reader lost previous selection: %q, %v", data, err)
	}
	for range 2 {
		if err := SetActiveBuildID(dir, ""); err != nil {
			t.Fatal(err)
		}
		check(dir, "")
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatalf("leftover files after reset: %v, %v", entries, err)
	}
}

func TestActiveVMMBuildRejectsCorruptOrSharedSelection(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, activeFile)
	id := strings.Repeat("a", 64)
	for _, bad := range []string{"", "main", strings.ToUpper(id), id + "\nextra", id + "\n\n"} {
		if err := os.WriteFile(path, []byte(bad), 0600); err != nil {
			t.Fatal(err)
		}
		want := "active VMM selection is invalid\n  selection file: " + path +
			"\n  problem: VMM build ID must contain exactly 64 lowercase hexadecimal characters" +
			"\n  hint: run 'vm vmm use default' to clear the selection"
		got, err := ActiveBuildID(dir)
		if got != "" || !diagnostic.IsCode(err, diagnostic.CodeCorrupt) || err.Error() != want ||
			!diagnostic.IsCode(errors.Unwrap(err), diagnostic.CodeInvalidInput) {
			t.Fatalf("malformed selection %q returned %q, %v", bad, got, err)
		}
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	want := "active VMM selection must be an owner-only regular file\n  selection file: " + path +
		"\n  observed mode: -rw-r--r--\n  hint: run 'vm vmm use default' to clear the selection"
	if _, err := ActiveBuildID(dir); !diagnostic.IsCode(err, diagnostic.CodePermission) || err.Error() != want {
		t.Fatalf("insecure selection: %v", err)
	}
}

func TestActiveVMMBuildRejectsSymlinks(t *testing.T) {
	dir, target := t.TempDir(), t.TempDir()
	id := strings.Repeat("a", 64)
	if err := SetActiveBuildID(target, id); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, activeFile)
	if err := os.Symlink(filepath.Join(target, activeFile), path); err != nil {
		t.Fatal(err)
	}
	want := "active VMM selection cannot be opened\n  expected path: " + path + "\n  system error: " + unix.ELOOP.Error()
	if _, err := ActiveBuildID(dir); !errors.Is(err, unix.ELOOP) || err.Error() != want {
		t.Fatalf("followed a symlink selection: %v", err)
	}
	if err := SetActiveBuildID(dir, ""); err != nil {
		t.Fatal(err)
	}
	stateLink := filepath.Join(dir, "linked")
	if err := os.Symlink(target, stateLink); err != nil {
		t.Fatal(err)
	}
	if err := SetActiveBuildID(stateLink, strings.Repeat("b", 64)); !diagnostic.IsCode(err, diagnostic.CodeUnavailable) {
		t.Fatalf("followed a state symlink: %v", err)
	}
	if got, err := ActiveBuildID(target); err != nil || got != id {
		t.Fatalf("symlink target changed: %q, %v", got, err)
	}
}
