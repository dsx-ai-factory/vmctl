// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package host

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/nativeqemu"
)

func doctorQEMUFixture(t *testing.T, dir, id string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0755); err != nil {
		t.Fatal(err)
	}
	for _, isa := range []string{"x86_64", "aarch64"} {
		if err := os.WriteFile(filepath.Join(dir, "bin", "qemu-system-"+isa), []byte("fixture"), 0755); err != nil {
			t.Fatal(err)
		}
	}
	if err := nativeqemu.WriteManifest(t.Context(), dir, id, "11.1.0"); err != nil {
		t.Fatal(err)
	}
}

func TestDoctorVerifiesSelectedRuntimeInsteadOfPATH(t *testing.T) {
	dir := t.TempDir()
	id := strings.Repeat("a", 64)
	doctorQEMUFixture(t, dir, id)
	inspect := QEMUInspector(dir, id)
	path, err := inspect(t.Context(), "qemu-system-x86_64")
	if err != nil || path != filepath.Join(dir, "bin", "qemu-system-x86_64") {
		t.Fatalf("selected runtime = %q: %v", path, err)
	}
	if err := os.WriteFile(path, []byte("changed"), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := inspect(t.Context(), "qemu-system-x86_64"); err == nil {
		t.Fatal("doctor accepted changed runtime")
	}
}

func TestDoctorChecksNativeDefaultAlongsideCurrent(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	root, err := nativeqemu.UserRoot()
	if err != nil {
		t.Fatal(err)
	}
	id := nativeqemu.DefaultBuildID()
	current, preferred := t.TempDir(), filepath.Join(root, id)
	// Two installations with the same logical ID can have different files.
	doctorQEMUFixture(t, current, id)
	doctorQEMUFixture(t, preferred, id)
	inspector := testInspector(availableCommands())
	inspector.ConfigureQEMU("", "", "")
	inspector.ManagedQEMU = QEMUInspector(current, "")
	checks := requireChecks(t, inspector)
	if got := checks[len(checks)-1]; got != (Check{Name: "native-vmm", Required: true, OK: true, Detail: preferred}) {
		t.Fatalf("native check = %+v", got)
	}
	if err := os.WriteFile(filepath.Join(preferred, "unexpected"), []byte("extra"), 0600); err != nil {
		t.Fatal(err)
	}
	report, err := (ReadinessService{Inspector: inspector}).Inspect(t.Context())
	want := "QEMU runtime file inventory changed\n  runtime directory: " + preferred + "\n  expected files: 2\n  actual files: 3"
	if report.Ready || !diagnostic.IsCode(err, diagnostic.CodeConflict) || err.Error() != want {
		t.Fatalf("doctor accepted a damaged default or lost its diagnostic: %+v, %v", report, err)
	}
	// An explicit runtime replaces the default. A different project pin
	// overrides even that runtime for native-device starts.
	inspector.ConfigureQEMU(current, id, "")
	if !Ready(requireChecks(t, inspector)) {
		t.Fatal("the unused default invalidated the configured runtime")
	}
	pin := strings.Repeat("b", 64)
	pinned := filepath.Join(root, pin)
	doctorQEMUFixture(t, pinned, pin)
	inspector.ConfigureQEMU(current, id, pin)
	checks = requireChecks(t, inspector)
	if got := checks[len(checks)-1]; got.Name != "native-vmm" || got.Detail != pinned {
		t.Fatalf("doctor ignored the project pin: %+v", got)
	}
	if err := os.Remove(filepath.Join(current, "bin", "qemu-system-x86_64")); err != nil {
		t.Fatal(err)
	}
	if _, err := inspector.Checks(t.Context()); !diagnostic.IsCode(err, diagnostic.CodeConflict) {
		t.Fatalf("doctor ignored the broken host runtime: %v", err)
	}
}
