// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/logging"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

func TestFileStateRegistryPersistsSortedOwnerOnlyDirectories(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "config", "vm", "daemon-state-dirs.json")
	registry := &FileStateRegistry{Path: path}
	first := filepath.Join(root, "z-state")
	second := filepath.Join(root, "a-state")
	for _, directory := range []string{first, second, first} {
		if err := registry.Register(t.Context(), directory, vmdconfig.Default()); err != nil {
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

func TestFileStateRegistryUpdatesDirectoryConfiguration(t *testing.T) {
	root := t.TempDir()
	registry := &FileStateRegistry{Path: filepath.Join(root, "config", "vm", "daemon-state-dirs.json")}
	directory := filepath.Join(root, "state")
	config := vmdconfig.Default()
	if err := registry.Register(t.Context(), directory, config); err != nil {
		t.Fatal(err)
	}
	config.PowerRequestTimeout = 47 * time.Minute
	if err := registry.Register(t.Context(), directory, config); err != nil {
		t.Fatal(err)
	}
	stored, err := registry.Configuration(directory)
	if err != nil {
		t.Fatal(err)
	}
	if stored != config {
		t.Fatalf("stored configuration = %#v, want %#v", stored, config)
	}
}

func TestFileStateRegistryReadsVersionOneWithDefaults(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "daemon-state-dirs.json")
	directory := filepath.Join(root, "state")
	if err := os.WriteFile(path, []byte(fmt.Sprintf("{\"version\":1,\"directories\":[%q]}\n", directory)), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := &FileStateRegistry{Path: path}
	config, err := registry.Configuration(directory)
	if err != nil {
		t.Fatal(err)
	}
	if config != vmdconfig.Default() {
		t.Fatalf("migrated configuration = %#v, want defaults", config)
	}
}

func TestFileStateRegistryReadsVersionTwoWithDefaultLogLevel(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "daemon-state-dirs.json")
	directory := filepath.Join(root, "state")
	legacyConfig := vmdconfig.Default()
	legacyConfig.LogLevel = ""
	payload, err := json.Marshal(stateRegistryDocument{
		Version: legacyConfiguredStateRegistryVersion,
		Registrations: []stateRegistration{{
			Directory:     directory,
			Configuration: configurationSnapshot{Version: 1, Value: legacyConfig},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, append(payload, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	registry := &FileStateRegistry{Path: path}
	config, err := registry.Configuration(directory)
	if err != nil {
		t.Fatal(err)
	}
	if config.LogLevel != logging.LevelInfo {
		t.Fatalf("migrated log level = %q, want info", config.LogLevel)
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
			errorsByRegistration <- registry.Register(t.Context(), directory, vmdconfig.Default())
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
