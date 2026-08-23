// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

func TestFileStateRegistryPersistsSortedOwnerOnlyDirectories(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "config", "vm", "daemon-state-dirs.json")
	registry := &FileStateRegistry{Path: path}
	first := filepath.Join(root, "z-state")
	second := filepath.Join(root, "a-state")
	for _, directory := range []string{first, second, first} {
		if err := registry.Register(t.Context(), directory); err != nil {
			t.Fatal(err)
		}
	}
	directories, err := registry.Directories()
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{second, first}; !reflect.DeepEqual(directories, want) {
		t.Fatalf("directories = %#v, want %#v", directories, want)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("registry permissions = %o, want 600", info.Mode().Perm())
	}
}

func TestFileStateRegistrySerializesConcurrentRegistrations(t *testing.T) {
	root := t.TempDir()
	registry := &FileStateRegistry{Path: filepath.Join(root, "config", "vm", "daemon-state-dirs.json")}
	const count = 16
	errorsByRegistration := make(chan error, count)
	want := make([]string, 0, count)
	var registrations sync.WaitGroup
	registrations.Add(count)
	for index := 0; index < count; index++ {
		directory := filepath.Join(root, fmt.Sprintf("state-%02d", index))
		want = append(want, directory)
		go func() {
			defer registrations.Done()
			errorsByRegistration <- registry.Register(t.Context(), directory)
		}()
	}
	registrations.Wait()
	close(errorsByRegistration)
	for err := range errorsByRegistration {
		if err != nil {
			t.Fatalf("Register() error = %v", err)
		}
	}

	directories, err := registry.Directories()
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(directories, want) {
		t.Fatalf("directories = %#v, want %#v", directories, want)
	}
}
