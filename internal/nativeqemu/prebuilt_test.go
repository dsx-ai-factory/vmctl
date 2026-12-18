// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package nativeqemu

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"golang.org/x/sys/unix"
)

func TestActivationRetainsOldRuntimeAndRejectsFailedVerification(t *testing.T) {
	root := t.TempDir()
	id := strings.Repeat("a", 64)
	directory := runtimeFixture(t, t.TempDir(), id, "11.1.0")
	if err := os.Symlink("old", filepath.Join(root, "current")); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("wrong binary version")
	if _, err := activate(t.Context(), root, directory, id, func(context.Context, string, Manifest) error { return cause }); !errors.Is(err, cause) {
		t.Fatalf("lost cause: %v", err)
	}
	current, err := os.Readlink(filepath.Join(root, "current"))
	if err != nil || current != "old" {
		t.Fatalf("failed activation changed default: %q %v", current, err)
	}
	if _, err := activate(t.Context(), root, directory, id, func(context.Context, string, Manifest) error { return nil }); err != nil {
		t.Fatal(err)
	}
	actual, err := filepath.EvalSymlinks(filepath.Join(root, "current"))
	if err != nil || actual != directory {
		t.Fatalf("activation: %q %v", actual, err)
	}
	if _, err := ValidateDirectory(t.Context(), filepath.Join(root, id), id); err != nil {
		t.Fatal(err)
	}
}

func TestHostArchiveActivationFailures(t *testing.T) {
	id := strings.Repeat("a", 64)
	archive, digest := runtimeArchiveFixture(t, runtimeFixture(t, t.TempDir(), id, "11.1.0"))
	conflict := &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "QEMU runtime identity does not match"}
	for _, tc := range []struct {
		name  string
		cause error
		code  diagnostic.Code
	}{
		{"permission", &os.PathError{Op: "open", Path: "bin", Err: os.ErrPermission}, diagnostic.CodePermission},
		{"canceled", context.Canceled, diagnostic.CodeUnavailable},
		{"structured", errors.Join(conflict, context.Canceled), diagnostic.CodeConflict},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			installed := filepath.Join(root, id)
			active, err := installHostArchive(t.Context(), root, "file://"+archive, digest, id, func(_ context.Context, _, directory, expected string) (string, error) {
				if directory != installed || expected != id {
					t.Fatalf("activation directory = %q, expected build = %q", directory, expected)
				}
				return "", tc.cause
			})
			if active != "" || !diagnostic.IsCode(err, tc.code) || !errors.Is(err, tc.cause) {
				t.Fatalf("activation = %q, %v, want %s wrapping %v", active, err, tc.code, tc.cause)
			}
			if tc.code == diagnostic.CodeConflict {
				if err != tc.cause {
					t.Fatalf("structured activation error was replaced: %v", err)
				}
				return
			}
			want := "QEMU runtime could not be activated\n  runtime directory: " + installed + "\n  system error: " + tc.cause.Error()
			if err.Error() != want {
				t.Fatalf("activation error = %q, want %q", err, want)
			}
		})
	}
}

func TestPrebuiltChecksumFailureDoesNotActivate(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(t.TempDir(), "runtime.tar.gz")
	if err := os.WriteFile(archive, []byte("invalid archive"), 0600); err != nil {
		t.Fatal(err)
	}
	_, err := InstallArchive(t.Context(), root, "file://"+archive, strings.Repeat("a", 64), "")
	if err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("error: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(root, "current")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("activated invalid archive: %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 0 {
		t.Fatalf("download cleanup: %v %v", entries, err)
	}
}

func TestArchiveRejectsEscapingPathsAndLinks(t *testing.T) {
	for _, header := range []*tar.Header{
		{Name: "../escape", Typeflag: tar.TypeReg, Mode: 0600},
		{Name: "/absolute", Typeflag: tar.TypeReg, Mode: 0600},
		{Name: "outside", Typeflag: tar.TypeSymlink, Linkname: "../escape"},
		{Name: "outside", Typeflag: tar.TypeLink, Linkname: "../escape"},
	} {
		t.Run(header.Name+header.Linkname, func(t *testing.T) {
			archive := filepath.Join(t.TempDir(), "runtime.tar.gz")
			file, err := os.Create(archive)
			if err != nil {
				t.Fatal(err)
			}
			gz := gzip.NewWriter(file)
			tw := tar.NewWriter(gz)
			if err := errors.Join(tw.WriteHeader(header), tw.Close(), gz.Close(), file.Close()); err != nil {
				t.Fatal(err)
			}
			if err := extractArchive(t.Context(), archive, t.TempDir()); err == nil {
				t.Fatal("accepted escaping archive entry")
			}
		})
	}
}

func TestPrebuiltCannotSilentlyReuseDifferentContents(t *testing.T) {
	id := strings.Repeat("a", 64)
	root := t.TempDir()
	runtimeFixture(t, root, id, "11.1.0")
	source := runtimeFixture(t, t.TempDir(), id, "11.1.0")
	if err := os.WriteFile(filepath.Join(source, "bin", "qemu-system-x86_64"), []byte("different build"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := WriteManifest(t.Context(), source, id, "11.1.0"); err != nil {
		t.Fatal(err)
	}
	archivePath, digest := runtimeArchiveFixture(t, source)
	_, err := InstallArchive(t.Context(), root, "file://"+archivePath, digest, id)
	want := "QEMU build ID is already installed with different contents\n  build ID: " + id + "\n  installed directory: " + filepath.Join(root, id) + "\n  hint: use an artifact with a distinct build ID; the existing runtime has been retained"
	if err == nil || err.Error() != want {
		t.Fatalf("conflicting artifact: %v", err)
	}
}

func runtimeArchiveFixture(t *testing.T, source string) (string, string) {
	t.Helper()
	archivePath := filepath.Join(t.TempDir(), "runtime.tar.gz")
	file, err := os.Create(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	for _, name := range []string{ManifestName, "bin/qemu-system-x86_64", "bin/qemu-system-aarch64"} {
		data, err := os.ReadFile(filepath.Join(source, name))
		if err != nil {
			t.Fatal(err)
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Typeflag: tar.TypeReg, Mode: 0755, Size: int64(len(data))}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := errors.Join(tw.Close(), gz.Close(), file.Close()); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(archivePath)
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(data)
	return archivePath, hex.EncodeToString(digest[:])
}

func TestVMMInstallUserArchiveOnceAcrossConcurrentRequests(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	id := strings.Repeat("a", 64)
	archive, digest := runtimeArchiveFixture(t, runtimeFixture(t, t.TempDir(), id, "11.1.0"))
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		http.ServeFile(w, r, archive)
	}))
	defer server.Close()

	root, err := UserRoot()
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(root, id)
	type result struct {
		dir string
		err error
	}
	results := make(chan result, 4)
	ctx := t.Context()
	for range cap(results) {
		go func() {
			dir, err := InstallUserArchive(ctx, id, server.URL+"/runtime.tar.gz", digest)
			results <- result{dir, err}
		}()
	}
	for range cap(results) {
		if got := <-results; got.err != nil || got.dir != want {
			t.Errorf("install = %q, %v, want %q", got.dir, got.err, want)
		}
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 2 || entries[0].Name() != ".install.lock" || entries[1].Name() != id {
		t.Fatalf("expected one installation and no activation or staging files: %v, %v", entries, err)
	}
	if _, err := ValidateDirectory(ctx, want, id); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(want)
	if err != nil {
		t.Fatal(err)
	}
	if dir, err := InstallUserArchive(ctx, id, "file:///missing/archive", digest); err != nil || dir != want {
		t.Fatalf("offline reuse = %q, %v", dir, err)
	}
	after, err := os.Stat(want)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("installation was replaced on reuse: %v", err)
	}
	if err := os.WriteFile(filepath.Join(want, "bin", "qemu-system-x86_64"), []byte("corruption"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := InstallUserArchive(ctx, id, server.URL+"/runtime.tar.gz", digest); !diagnostic.IsCode(err, diagnostic.CodeConflict) {
		t.Fatalf("corruption was ignored: %v", err)
	}
	if got := calls.Load(); got != 1 {
		t.Fatalf("mirror requests = %d, want 1", got)
	}
}

func TestVMMInstallUserArchiveRejectsInvalidInputs(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	id := strings.Repeat("a", 64)
	for _, tc := range []struct{ id, digest, want string }{
		{"../current", id, "VMM build ID must contain exactly 64 lowercase hexadecimal characters"},
		{id, "", "prebuilt QEMU archive requires a SHA-256 digest\n  build ID: " + id + "\n  hint: provide the archive's 64-character hexadecimal SHA-256 digest"},
		{id, id, "QEMU archive URL must use HTTPS, HTTP, or an absolute file URL"},
	} {
		_, err := InstallUserArchive(t.Context(), tc.id, "relative", tc.digest)
		if !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) || err.Error() != tc.want {
			t.Fatalf("install error = %v, want %s", err, tc.want)
		}
	}
}

func TestVMMUserRegistrySharedAcrossHostArchitectures(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	base := filepath.Join(data, "vm", "vmm")
	root, err := UserRoot()
	if err != nil || root != filepath.Join(base, runtime.GOARCH) {
		t.Fatalf("user root = %q, %v", root, err)
	}
	ctx, id := t.Context(), DefaultBuildID()
	flat := runtimeFixture(t, base, id, "11.1.0")
	archive, digest := runtimeArchiveFixture(t, flat)
	if path, err := InstallUserArchive(ctx, id, "file:///missing", digest); err != nil || path != flat {
		t.Fatalf("compatible flat installation was not reused: %q, %v", path, err)
	}
	if path, _, err := ResolvePin(ctx, id, "", ""); err != nil || path != flat {
		t.Fatalf("compatible flat installation was not selected: %q, %v", path, err)
	}
	if installed, err := DefaultInstalled(); err != nil || !installed {
		t.Fatalf("default flat installation: %t, %v", installed, err)
	}

	// A prior install on another machine must not displace this host's
	// registration or prevent installation of its architecture's archive.
	setForeignArchitecture(t, flat, id)
	other := runtimeFixture(t, filepath.Join(base, "other"), id, "11.1.0")
	setForeignArchitecture(t, other, id)
	hostRoot := t.TempDir()
	host := runtimeFixture(t, hostRoot, id, "11.1.0")
	if path, _, err := lookupPin(ctx, id, root, hostRoot); err != nil || path != host {
		t.Fatalf("foreign flat install masked host registration: %q, %v", path, err)
	}
	checkCatalog := func(want string) {
		t.Helper()
		rows, err := listBuilds(root, hostRoot, "", "", "", "")
		if err != nil || len(rows) != 1 || rows[0].Directory != want || !rows[0].Installed || !rows[0].Default {
			t.Fatalf("catalog = %+v, %v, want %q", rows, err, want)
		}
	}
	checkCatalog(host)
	want := filepath.Join(root, id)
	if path, err := InstallUserArchive(ctx, id, "file://"+archive, digest); err != nil || path != want {
		t.Fatalf("install = %q, %v, want %q", path, err, want)
	}
	checkCatalog(want)
	if path, _, err := Find(ctx, "", id, "11.1.0"); err != nil || path != want {
		t.Fatalf("restore = %q, %v, want %q", path, err, want)
	}
	for _, dir := range []string{flat, other} {
		if m, err := readManifestFile(dir); err != nil || m.HostArchitecture != "other" {
			t.Fatalf("foreign build changed at %q: %+v, %v", dir, m, err)
		}
	}
}

func TestVMMInstallUserArchiveWaitsForSourceBuild(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	root, err := UserRoot()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(root, 0700); err != nil {
		t.Fatal(err)
	}
	lock, err := os.OpenFile(filepath.Join(root, ".install.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := lock.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	id := strings.Repeat("b", 64)
	_, err = InstallUserArchive(ctx, id, "file:///missing/archive", id)
	want := "VMM installation directory cannot be locked\n  runtime directory: " + root + "\n  system error: context deadline exceeded"
	if !errors.Is(err, context.DeadlineExceeded) || !diagnostic.IsCode(err, diagnostic.CodeUnavailable) || err.Error() != want {
		t.Fatalf("lock wait error = %v, want %s", err, want)
	}
}

func TestVMMInstallUserArchiveDoesNotPublishBadArtifacts(t *testing.T) {
	for _, reason := range []string{"digest", "build ID", "host", "inventory"} {
		t.Run(reason, func(t *testing.T) {
			t.Setenv("XDG_DATA_HOME", t.TempDir())
			root, err := UserRoot()
			if err != nil {
				t.Fatal(err)
			}
			id := strings.Repeat("a", 64)
			source := runtimeFixture(t, t.TempDir(), id, "11.1.0")
			switch reason {
			case "build ID":
				id = strings.Repeat("b", 64)
			case "host":
				m, err := ValidateDirectory(t.Context(), source, id)
				if err != nil {
					t.Fatal(err)
				}
				m.HostArchitecture = "other-" + runtime.GOARCH
				data, err := json.Marshal(m)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(source, ManifestName), data, 0600); err != nil {
					t.Fatal(err)
				}
			case "inventory":
				if err := os.WriteFile(filepath.Join(source, "bin", "qemu-system-aarch64"), []byte("changed"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			archive, digest := runtimeArchiveFixture(t, source)
			expected := digest
			if reason == "digest" {
				expected = strings.Repeat("0", 64)
			}
			_, err = InstallUserArchive(t.Context(), id, "file://"+archive, expected)
			if !diagnostic.IsCode(err, diagnostic.CodeConflict) {
				t.Fatalf("invalid %s: %v", reason, err)
			}
			if reason == "digest" {
				want := "prebuilt QEMU archive checksum does not match\n  expected SHA-256: " + expected + "\n  actual SHA-256: " + digest
				if err.Error() != want {
					t.Fatalf("digest error = %v, want %s", err, want)
				}
			}
			if entries, err := os.ReadDir(root); err != nil || len(entries) != 1 || entries[0].Name() != ".install.lock" {
				t.Fatalf("unexpected files after failure: %v, %v", entries, err)
			}
		})
	}
}

func TestArchiveRejectsOversizedEntryBeforeExtraction(t *testing.T) {
	archive := filepath.Join(t.TempDir(), "runtime.tar.gz")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	gz := gzip.NewWriter(file)
	tw := tar.NewWriter(gz)
	if err := tw.WriteHeader(&tar.Header{Name: "oversized", Typeflag: tar.TypeReg, Mode: 0755, Size: (8 << 30) + 1}); err != nil {
		t.Fatal(err)
	}
	// Deliberately omit the body: the size must be rejected before any read or write.
	if err := errors.Join(gz.Close(), file.Close()); err != nil {
		t.Fatal(err)
	}
	destination := t.TempDir()
	err = extractArchive(t.Context(), archive, destination)
	if err == nil || err.Error() != "QEMU archive exceeds the 8 GiB extraction limit" {
		t.Fatalf("oversized entry: %v", err)
	}
	if _, err := os.Stat(filepath.Join(destination, "oversized")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("oversized file created: %v", err)
	}
}
