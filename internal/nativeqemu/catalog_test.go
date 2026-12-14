// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package nativeqemu

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
)

func TestVMMCatalog(t *testing.T) {
	user, host := t.TempDir(), t.TempDir()
	a, b, c := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	runtimeFixture(t, host, a, "10.1")
	preferred := runtimeFixture(t, user, a, "10.1")
	registered := runtimeFixture(t, host, b, "10.2")
	legacy := filepath.Join(host, strings.Repeat("d", 64))
	if err := os.Mkdir(legacy, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(b, filepath.Join(host, "current")); err != nil {
		t.Fatal(err)
	}
	rows, err := listBuilds(user, host, c, a, "", "")
	if err != nil {
		t.Fatal(err)
	}
	want := []Build{
		{ID: a, Version: "10.1", Directory: preferred, Installed: true, Active: true},
		{ID: b, Version: "10.2", Directory: registered, Installed: true},
		{ID: c, Project: true},
		{ID: DefaultBuildID(), Version: "11.1.0", Default: true},
	}
	slices.SortFunc(want, func(a, b Build) int { return strings.Compare(a.ID, b.ID) })
	if !slices.Equal(rows, want) {
		t.Fatalf("builds = %+v, want %+v", rows, want)
	}
	configured := runtimeFixture(t, t.TempDir(), a, "10.1")
	rows, err = listBuilds(user, host, a, a, configured, a)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Contains(rows, Build{ID: a, Version: "10.1", Directory: configured, Installed: true, Active: true, Project: true}) {
		t.Fatalf("configured = %+v", rows)
	}
}

func TestVMMCatalogDirectoryFailure(t *testing.T) {
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, nil, 0600); err != nil {
		t.Fatal(err)
	}
	_, err := listBuilds(path, t.TempDir(), "", "", "", "")
	var cause *os.PathError
	if !diagnostic.IsCode(err, diagnostic.CodeUnavailable) || !errors.As(err, &cause) {
		t.Fatalf("error = %v", err)
	}
	want := "VMM registry cannot be inspected\n  expected path: " + path + "\n  system error: " + cause.Error()
	if err.Error() != want {
		t.Fatalf("error = %v, want %s", err, want)
	}
}
