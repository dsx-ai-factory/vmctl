// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package nativeqemu

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"golang.org/x/sys/unix"
)

func TestVMMCatalog(t *testing.T) {
	user, host := t.TempDir(), t.TempDir()
	a, b, c := strings.Repeat("a", 64), strings.Repeat("b", 64), strings.Repeat("c", 64)
	runtimeFixture(t, host, a, "10.1")
	preferred := runtimeFixture(t, user, a, "10.1")
	registered := runtimeFixture(t, host, b, "10.2")
	for _, root := range []string{host, user} {
		if err := os.Mkdir(filepath.Join(root, strings.Repeat("d", 64)), 0700); err != nil {
			t.Fatal(err)
		}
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

func TestVMMCatalogDanglingDefaultRegistration(t *testing.T) {
	for _, source := range []string{"host", "user"} {
		t.Run(source, func(t *testing.T) {
			user, host := filepath.Join(t.TempDir(), runtime.GOARCH), t.TempDir()
			id := DefaultBuildID()
			root := host
			if source == "user" {
				if err := os.Mkdir(user, 0700); err != nil {
					t.Fatal(err)
				}
				root = user
				runtimeFixture(t, host, id, "11.1.0")
			}
			target := runtimeFixture(t, t.TempDir(), id, "11.1.0")
			link := filepath.Join(root, id)
			if err := os.Symlink(target, link); err != nil {
				t.Fatal(err)
			}
			if installed, err := defaultInstalled(user, host); err != nil || !installed {
				t.Fatalf("valid default: %t, %v", installed, err)
			}
			if err := os.Rename(target, target+"-moved"); err != nil {
				t.Fatal(err)
			}
			if installed, err := defaultInstalled(user, host); err != nil || installed {
				t.Fatalf("dangling default: %t, %v", installed, err)
			}
			if _, _, err := lookupPin(t.Context(), id, user, host); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("explicit pin did not fail closed: %v", err)
			}
			rows, err := listBuilds(user, host, "", "", "", "")
			if err != nil || len(rows) != 1 {
				t.Fatalf("catalog = %+v, %v", rows, err)
			}
			row := rows[0]
			if !row.Default || row.Installed || row.Directory != link || !errors.Is(row.Problem, os.ErrNotExist) {
				t.Fatalf("dangling registration = %+v", row)
			}
			want := "QEMU runtime registration target is unavailable\n  runtime registration: " + link +
				"\n  system error: stat " + link + ": " + unix.ENOENT.Error()
			if row.Problem.Error() != want {
				t.Fatalf("problem = %q, want %q", row.Problem, want)
			}
		})
	}
}

func TestVMMCatalogDanglingFlatRegistrationAllowsHostFallback(t *testing.T) {
	legacy, host := t.TempDir(), t.TempDir()
	user := filepath.Join(legacy, runtime.GOARCH)
	id := DefaultBuildID()
	path := runtimeFixture(t, host, id, "11.1.0")
	if err := os.Symlink("missing", filepath.Join(legacy, id)); err != nil {
		t.Fatal(err)
	}
	if installed, err := defaultInstalled(user, host); err != nil || !installed {
		t.Fatalf("host default unavailable: %t, %v", installed, err)
	}
	rows, err := listBuilds(user, host, "", "", "", "")
	if err != nil || len(rows) != 1 || !rows[0].Installed || rows[0].Directory != path {
		t.Fatalf("host registration = %+v, %v", rows, err)
	}
}

func TestVMMCatalogMissingManifestBlocksLowerPriorityBuild(t *testing.T) {
	for _, source := range []string{"host", "flat user"} {
		t.Run(source, func(t *testing.T) {
			legacy, host := t.TempDir(), t.TempDir()
			user := filepath.Join(legacy, runtime.GOARCH)
			id := DefaultBuildID()
			if source == "host" {
				runtimeFixture(t, host, id, "11.1.0")
			} else {
				runtimeFixture(t, legacy, id, "11.1.0")
			}
			blocked := filepath.Join(user, id)
			if err := os.MkdirAll(blocked, 0700); err != nil {
				t.Fatal(err)
			}
			rows, err := listBuilds(user, host, id, id, "", "")
			if err != nil || len(rows) != 1 {
				t.Fatalf("catalog = %+v, %v", rows, err)
			}
			row := rows[0]
			if row.Installed || row.Directory != blocked || !row.Default || !row.Project || !row.Active {
				t.Fatalf("shadowed build advertised as usable or lost selections: %+v", row)
			}
			var cause *os.PathError
			if !errors.Is(row.Problem, os.ErrNotExist) || !errors.As(row.Problem, &cause) || cause.Path != filepath.Join(blocked, ManifestName) {
				t.Fatalf("missing manifest cause = %v", row.Problem)
			}
			want := "QEMU runtime manifest is unavailable\n  runtime directory: " + blocked + "\n  system error: " + cause.Error()
			if row.Problem.Error() != want {
				t.Fatalf("problem = %q, want %q", row.Problem, want)
			}
			if _, _, err := lookupPin(t.Context(), id, user, host); !errors.Is(err, os.ErrNotExist) {
				t.Fatalf("pin lookup used shadowed build: %v", err)
			}
		})
	}
}

func TestVMMCatalogIsolatesInvalidRegistrations(t *testing.T) {
	user := filepath.Join(t.TempDir(), runtime.GOARCH)
	host := t.TempDir()
	good, broken := strings.Repeat("a", 64), strings.Repeat("b", 64)
	foreign, linked := strings.Repeat("c", 64), strings.Repeat("d", 64)
	healthy := runtimeFixture(t, host, good, "11.1.0")
	invalid := runtimeFixture(t, user, broken, "11.1.0")
	if err := os.WriteFile(filepath.Join(invalid, ManifestName), []byte("{"), 0600); err != nil {
		t.Fatal(err)
	}
	foreignDir := runtimeFixture(t, filepath.Dir(user), foreign, "11.1.0")
	setForeignArchitecture(t, foreignDir, foreign)
	linkedDir := filepath.Join(host, linked)
	if err := os.Mkdir(linkedDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(healthy, ManifestName), filepath.Join(linkedDir, ManifestName)); err != nil {
		t.Fatal(err)
	}
	loop := strings.Repeat("e", 64)
	if err := os.Symlink(loop, filepath.Join(user, loop)); err != nil {
		t.Fatal(err)
	}
	rows, err := listBuilds(user, host, broken, linked, "", "")
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]Build)
	for _, row := range rows {
		got[row.ID] = row
	}
	if !got[good].Installed || got[good].Directory != healthy || !got[broken].Project || !got[linked].Active {
		t.Fatalf("missing healthy build or selections: %+v", rows)
	}
	for id, want := range map[string]string{
		broken:  "QEMU runtime manifest is invalid\n  runtime directory: " + invalid + "\n  system error: unexpected end of JSON input",
		foreign: "QEMU runtime identity does not match\n  runtime directory: " + foreignDir + "\n  expected build ID: " + foreign + "\n  actual build ID: " + foreign + "\n  expected host architecture: " + runtime.GOARCH + "\n  actual host architecture: other",
		linked:  "QEMU runtime manifest is not a regular file\n  runtime directory: " + linkedDir,
	} {
		row := got[id]
		if row.Installed || row.Problem == nil || row.Problem.Error() != want {
			t.Errorf("row for %s = %+v, want uninstalled with problem %q", id, row, want)
		}
		if _, _, err := lookupPin(t.Context(), id, user, host); err == nil {
			t.Errorf("invalid build %s was selectable", id)
		}
	}
	var syntax *json.SyntaxError
	if !errors.As(got[broken].Problem, &syntax) {
		t.Fatalf("manifest cause lost: %v", got[broken].Problem)
	}
	if got[loop].Installed || !errors.Is(got[loop].Problem, unix.ELOOP) {
		t.Fatalf("broken registration cause lost: %+v", got[loop])
	}
}

func TestVMMCatalogManifestReadFailure(t *testing.T) {
	for _, tc := range []struct {
		cause error
		fatal bool
	}{
		{os.ErrPermission, false},
		{unix.ENOTDIR, false},
		{unix.ELOOP, false},
		{unix.EIO, true},
	} {
		err := manifestError("QEMU runtime manifest is unavailable", "/registry", &os.PathError{Op: "open", Path: ManifestName, Err: tc.cause})
		if registryIOFailure(err) != tc.fatal {
			t.Errorf("fatal classification for %v, want %v", tc.cause, tc.fatal)
		}
	}
}

func setForeignArchitecture(t *testing.T, dir, id string) {
	t.Helper()
	m, err := readManifest(dir, id)
	if err != nil {
		t.Fatal(err)
	}
	m.HostArchitecture = "other"
	data, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ManifestName), data, 0600); err != nil {
		t.Fatal(err)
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
