// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestOpenSerialReadsValidatedRuntimeArtifact(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	runtimeDir := filepath.Join(parent, "vm")
	machineDir := filepath.Join(runtimeDir, "machine-id")
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(machineDir, serialLogName)
	if err := os.WriteFile(path, []byte("guest console\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reader, err := (&Live{RuntimeDir: runtimeDir}).OpenSerial(Target{ID: "machine-id"})
	if err != nil {
		t.Fatal(err)
	}
	data, readErr := io.ReadAll(reader)
	closeErr := reader.Close()
	if readErr != nil || closeErr != nil || string(data) != "guest console\n" {
		t.Fatalf("serial log = %q, read=%v close=%v", data, readErr, closeErr)
	}
}

func TestOpenSerialRejectsSymbolicLink(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	runtimeDir := filepath.Join(parent, "vm")
	machineDir := filepath.Join(runtimeDir, "machine-id")
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "outside.log")
	if err := os.WriteFile(outside, []byte("private\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(machineDir, serialLogName)
	if err := os.Symlink(outside, path); err != nil {
		t.Fatal(err)
	}

	_, err := (&Live{RuntimeDir: runtimeDir}).OpenSerial(Target{ID: "machine-id"})
	var pathErr *PathError
	if !errors.As(err, &pathErr) || !errors.Is(err, ErrUnsafeRuntimeDirectory) || pathErr.Path != path || pathErr.Reason != "expected a regular file; found symbolic link" {
		t.Fatalf("OpenSerial() error = %#v", err)
	}
}

func TestOpenSerialDoesNotCreateMissingRuntimeDirectory(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	runtimeDir := filepath.Join(parent, "vm")
	_, err := (&Live{RuntimeDir: runtimeDir}).OpenSerial(Target{ID: "machine-id"})
	if err == nil {
		t.Fatal("OpenSerial() succeeded without a runtime directory")
	}
	if _, statErr := os.Stat(runtimeDir); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("missing runtime directory was created: %v", statErr)
	}
}
