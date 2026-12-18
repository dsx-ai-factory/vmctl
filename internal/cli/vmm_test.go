// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package cli

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/app"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/nativeqemu"
)

// Use inert files so these command tests exercise the actual installer
// without requiring a daemon, host setup, compiler, or executable QEMU.
func vmmArchive(t *testing.T, id string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0700); err != nil {
		t.Fatal(err)
	}
	files := []string{"bin/qemu-system-x86_64", "bin/qemu-system-aarch64"}
	for _, file := range files {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("fixture"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	if err := nativeqemu.WriteManifest(t.Context(), dir, id, "11.0.1"); err != nil {
		t.Fatal(err)
	}
	var data bytes.Buffer
	gz := gzip.NewWriter(&data)
	archive := tar.NewWriter(gz)
	for _, file := range append(files, nativeqemu.ManifestName) {
		b, err := os.ReadFile(filepath.Join(dir, file))
		if err != nil {
			t.Fatal(err)
		}
		if err := archive.WriteHeader(&tar.Header{Name: file, Mode: 0700, Size: int64(len(b))}); err != nil {
			t.Fatal(err)
		}
		if _, err := archive.Write(b); err != nil {
			t.Fatal(err)
		}
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "runtime.tar.gz")
	if err := os.WriteFile(path, data.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	return path, fmt.Sprintf("%x", sha256.Sum256(data.Bytes()))
}

func TestVMMCIWorkflow(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	first, second := t.TempDir(), t.TempDir()
	id := strings.Repeat("a", 64)
	path, digest := vmmArchive(t, id)
	config := fmt.Sprintf("vmm: {build-id: %q}\nnative-qemu:\n  prebuilt-url: %q\n  prebuilt-sha256: %q\n", id, "file://"+path, digest)
	if err := os.WriteFile(filepath.Join(first, ".vm.cfg"), []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	run := func(dir string, want int, args ...string) string {
		t.Helper()
		var out, errs bytes.Buffer
		cmd := New(&out, &errs)
		cmd.executionMode = executionClient
		code := cmd.Run(t.Context(), append([]string{"--state-dir", dir, "vmm"}, args...))
		if code != want || (code == 0 && errs.Len() != 0) || (code != 0 && out.Len() != 0) {
			t.Fatalf("%q: exit %d, out %s, errors %s", args, code, &out, &errs)
		}
		if code != 0 {
			return errs.String()
		}
		return out.String()
	}
	const missing = "vm: VMM installation requires an archive URL and checksum\n  hint: provide --mirror URL and --sha256 SHA256 together or set both native-qemu prebuilt options in .vm.cfg\n"
	if got := run(first, 2, "install", "--mirror", "file://"+path, id); got != missing {
		t.Fatalf("partial flags: %q", got)
	}
	var result map[string]string
	if err := json.Unmarshal([]byte(run(first, 0, "install", "--format", "json")), &result); err != nil {
		t.Fatal(err)
	}
	wantPath := filepath.Join(data, "vm", "vmm", runtime.GOARCH, id)
	if result["build_id"] != id || result["directory"] != wantPath {
		t.Fatalf("install: %v", result)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if got := run(second, 0, "install", id, "--mirror", "file://"+path, "--sha256", digest); got != wantPath+"\n" {
		t.Fatalf("already installed: %q", got)
	}
	load := func(dir string, installed bool) map[string]nativeqemu.Build {
		t.Helper()
		args := []string{"list", "--format", "json"}
		if installed {
			args = append(args, "--installed")
		}
		var rows []nativeqemu.Build
		if err := json.Unmarshal([]byte(run(dir, 0, args...)), &rows); err != nil {
			t.Fatal(err)
		}
		builds := map[string]nativeqemu.Build{}
		for _, row := range rows {
			if installed && !row.Installed {
				t.Fatalf("uninstalled entry %+v", row)
			}
			builds[row.ID] = row
		}
		return builds
	}
	initial := load(first, false)
	if !initial[nativeqemu.DefaultBuildID()].Default || !initial[id].Project || initial[id].Active || !initial[id].Installed || initial[id].Version != "11.0.1" {
		t.Fatalf("initial list %+v", initial)
	}
	if got := run(second, 0, "use", id); got != id+"\n" {
		t.Fatalf("use: %q", got)
	}
	if !strings.Contains(run(second, 1, "use", strings.Repeat("d", 64)), "pinned VMM build is not installed") {
		t.Fatal("missing runtime accepted")
	}
	if !load(second, true)[id].Active || load(first, true)[id].Active {
		t.Fatal("selection leaked across states or was lost on error")
	}
	if got := run(second, 0, "list", "--installed"); !strings.Contains(got, id) || !strings.Contains(got, "ACTIVE") {
		t.Fatalf("text list: %q", got)
	}
	if got := run(second, 0, "use", "default", "--format", "json"); !strings.Contains(got, `"active_build_id": ""`) || load(second, true)[id].Active {
		t.Fatalf("use default: %s", got)
	}

	broken := strings.Repeat("c", 64)
	badDir := filepath.Join(filepath.Dir(wantPath), broken)
	if err := os.Mkdir(badDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(wantPath, nativeqemu.ManifestName), filepath.Join(badDir, nativeqemu.ManifestName)); err != nil {
		t.Fatal(err)
	}
	var rows []struct {
		ID        string `json:"build_id"`
		Installed bool   `json:"installed"`
		Problem   string `json:"problem"`
	}
	if err := json.Unmarshal([]byte(run(second, 0, "list", "--format", "json")), &rows); err != nil {
		t.Fatal(err)
	}
	wantProblem := "QEMU runtime manifest is not a regular file\n  runtime directory: " + badDir
	found := false
	for _, row := range rows {
		if row.ID == broken {
			found = !row.Installed && row.Problem == wantProblem
		}
	}
	if !found {
		t.Fatalf("missing problem in JSON rows: %+v", rows)
	}
	if got := run(second, 0, "list"); !strings.Contains(got, "PROBLEM") || !strings.Contains(got, broken) || !strings.Contains(got, strings.ReplaceAll(wantProblem, "\n  ", ", ")) {
		t.Fatalf("missing problem in list: %q", got)
	}
	installed := load(second, true)
	if _, ok := installed[broken]; ok || !installed[id].Installed {
		t.Fatalf("unexpected installed list: %+v", installed)
	}
}

func TestVMMDescribeReportsRunningBuild(t *testing.T) {
	var out, errs bytes.Buffer
	active := strings.Repeat("a", 64)
	cmd := NewWithRuntimeFactory(&out, &errs, func(_ context.Context, scope app.Scope) (app.Runtime, error) {
		return app.Runtime{StateDir: scope.StateDir, Machines: app.MachineService{Inspect: func(_ context.Context, r app.MachineTargetRequest) (app.MachineResponse, error) {
			return app.MachineResponse{Machine: domain.Machine{Name: r.Target, State: domain.MachineRunning, QEMU: &domain.QEMURuntime{BuildID: "old"}, Runtime: &domain.Runtime{QEMU: &domain.QEMURuntime{BuildID: active, Version: "11.0.1"}}}}, nil
		}}}, nil
	})
	if code := cmd.Run(t.Context(), []string{"--state-dir", t.TempDir(), "describe", "node"}); code != 0 || !strings.Contains(out.String(), active) || strings.Contains(out.String(), "old") || !strings.Contains(out.String(), "11.0.1") {
		t.Fatalf("exit=%d out=%s err=%s", code, &out, &errs)
	}
}

func TestVMMBuildUsesPersonalRegistry(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	var out, errs bytes.Buffer
	id := nativeqemu.DefaultBuildID()
	cmd := NewWithRuntimeFactory(&out, &errs, func(_ context.Context, scope app.Scope) (app.Runtime, error) {
		if !scope.ProcessOnly {
			t.Fatal("build opened a state directory")
		}
		return app.Runtime{Host: app.HostService{BuildQEMU: func(_ context.Context, root string) (string, error) {
			if root != filepath.Join(data, "vm", "vmm", runtime.GOARCH) {
				t.Fatalf("root %s", root)
			}
			return filepath.Join(root, id), nil
		}}}, nil
	})
	if code := cmd.Run(t.Context(), []string{"vmm", "build", "--format", "json"}); code != 0 || !strings.Contains(out.String(), id) {
		t.Fatalf("exit=%d out=%s err=%s", code, &out, &errs)
	}
}

func TestVMMStackValidateAndConfigOffline(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	id := strings.Repeat("f", 64)
	for _, version := range []string{"0.5", "0.6", "0.7", "1.0"} {
		t.Run(version, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "stack.yaml")
			source := fmt.Sprintf("version: %q\nname: lab\nvmm: {build_id: %q}\nnetworks: {lan: {}}\n", version, id)
			if err := os.WriteFile(path, []byte(source), 0600); err != nil {
				t.Fatal(err)
			}
			for _, op := range []string{"validate", "config"} {
				var out, errs bytes.Buffer
				cmd := New(&out, &errs)
				cmd.executionMode = executionClient
				if code := cmd.Run(t.Context(), []string{"stack", op, "-f", path}); code != 0 || errs.Len() != 0 {
					t.Fatalf("%s: exit %d, %s", op, code, &errs)
				}
				if op == "config" && (!strings.Contains(out.String(), "build_id:") || !strings.Contains(out.String(), id)) {
					t.Fatalf("normalized config: %s", &out)
				}
			}
		})
	}
}
