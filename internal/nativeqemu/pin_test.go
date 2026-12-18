// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package nativeqemu

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
)

func TestVMMResolvePin(t *testing.T) {
	root := t.TempDir()
	t.Setenv("XDG_DATA_HOME", root)
	id := strings.Repeat("a", 64)
	userRoot := filepath.Join(root, "vm", "vmm")
	hostRoot := t.TempDir()
	host := runtimeFixture(t, hostRoot, id, "11.1.0")
	if got, _, err := lookupPin(t.Context(), id, userRoot, hostRoot); err != nil || got != host {
		t.Fatalf("host registration = %q, %v", got, err)
	}
	user := runtimeFixture(t, userRoot, id, "11.1.0")
	if got, _, err := lookupPin(t.Context(), id, userRoot, hostRoot); err != nil || got != user {
		t.Fatalf("user registration = %q, %v", got, err)
	}
	if got, _, err := ResolvePin(t.Context(), id, host, id); err != nil || got != host {
		t.Fatalf("explicit registration = %q, %v", got, err)
	}
	if got, _, err := Find(t.Context(), "", id, "11.1.0"); err != nil || got != user {
		t.Fatalf("restore registration = %q, %v", got, err)
	}
	if _, _, err := Find(t.Context(), "", id, "10.2.4"); !diagnostic.IsCode(err, diagnostic.CodeNotFound) {
		t.Fatalf("restore accepted wrong version: %v", err)
	}
	if err := os.WriteFile(filepath.Join(user, "bin", "qemu-system-aarch64"), []byte("changed"), 0700); err != nil {
		t.Fatal(err)
	}
	if _, _, err := lookupPin(t.Context(), id, userRoot, hostRoot); !diagnostic.IsCode(err, diagnostic.CodeConflict) {
		t.Fatalf("invalid user runtime should prevent fallback: %v", err)
	}
}

func TestVMMMissingPinAndInvalidDirectory(t *testing.T) {
	id := strings.Repeat("b", 64)
	userRoot, hostRoot := t.TempDir(), t.TempDir()
	user, host := filepath.Join(userRoot, id), filepath.Join(hostRoot, id)
	if err := os.Symlink(runtimeFixture(t, hostRoot, strings.Repeat("c", 64), "11.1.0"), filepath.Join(hostRoot, "current")); err != nil {
		t.Fatal(err)
	}
	want := "pinned VMM build is not installed\n  required build ID: " + id +
		"\n  expected user directory: " + user + "\n  expected host directory: " + host +
		"\n  hint: install the matching QEMU build for this host or update the VMM pin"
	if _, _, err := lookupPin(t.Context(), id, userRoot, hostRoot); !diagnostic.IsCode(err, diagnostic.CodeNotFound) || err.Error() != want {
		t.Fatalf("missing build error = %v, want %s", err, want)
	}
	if err := os.Symlink("missing", user); err != nil {
		t.Fatal(err)
	}
	_, _, err := lookupPin(t.Context(), id, userRoot, hostRoot)
	var cause *os.PathError
	if !errors.Is(err, os.ErrNotExist) || !errors.As(err, &cause) {
		t.Fatalf("missing underlying error: %v", err)
	}
	want = "pinned VMM directory cannot be resolved\n  build ID: " + id + "\n  runtime directory: " + user + "\n  system error: " + cause.Error()
	if err.Error() != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}

func TestVMMPinRejectsInvalidIdentityBeforeLookup(t *testing.T) {
	for _, id := range []string{"", "../current", strings.Repeat("C", 64)} {
		_, _, err := ResolvePin(t.Context(), id, "/unused", id)
		if !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) || err.Error() != "VMM build ID must contain exactly 64 lowercase hexadecimal characters" {
			t.Fatalf("selection of invalid ID %q: %v", id, err)
		}
	}
}

func TestVMMPinReportsUnreadableRegistration(t *testing.T) {
	root := t.TempDir()
	id := strings.Repeat("c", 64)
	invalid := filepath.Join(root, "file")
	if err := os.WriteFile(invalid, nil, 0600); err != nil {
		t.Fatal(err)
	}
	_, _, err := lookupPin(t.Context(), id, invalid, root)
	var cause *os.PathError
	if !diagnostic.IsCode(err, diagnostic.CodeUnavailable) || !errors.As(err, &cause) {
		t.Fatalf("expected a wrapped path error, got %v", err)
	}
	want := "pinned VMM build cannot be inspected\n  build ID: " + id +
		"\n  runtime directory: " + filepath.Join(invalid, id) + "\n  system error: " + cause.Error()
	if err.Error() != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}
