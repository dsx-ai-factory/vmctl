// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package host

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	toolapparmor "github.com/nvidia-dev/vmctl/internal/clients/apparmor"
	apparmordry "github.com/nvidia-dev/vmctl/internal/clients/apparmor/dryrun"
)

const packagedSwtpmProfile = "#include <tunables/global>\nprofile swtpm /usr/bin/swtpm {\n  #include <local/usr.bin.swtpm>\n  owner @{HOME}/** rwk,\n}\n"

func TestSetupConfiguresSwtpmAppArmor(t *testing.T) {
	root := t.TempDir()
	manager, tools := testSetupManager(t, root, &bytes.Buffer{})
	profile := filepath.Join(root, "etc/apparmor.d/usr.bin.swtpm")
	local := filepath.Join(root, "etc/apparmor.d/local/usr.bin.swtpm")
	if err := os.WriteFile(profile, []byte(packagedSwtpmProfile), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Dir(local), 0o755); err != nil {
		t.Fatal(err)
	}
	original := "# administrator additions\nowner /srv/custom-tpm/** rwk,\n"
	if err := os.WriteFile(local, []byte(original), 0o644); err != nil {
		t.Fatal(err)
	}
	options := SetupOptions{Apply: true, SkipDeps: true, Development: true, UserID: 1000}
	if err := manager.Setup(t.Context(), options); err != nil {
		t.Fatal(err)
	}
	first, err := os.ReadFile(local)
	if err != nil {
		t.Fatal(err)
	}
	want := original + "\n# vm: managed TPM runtime files\nowner /run/user/[0-9]*/vm/*/*/{swtpm.log,swtpm.pid,swtpm.sock} rw,\n"
	if string(first) != want {
		t.Fatalf("local policy = %q, want %q", first, want)
	}
	if !tools.apparmor.Loaded()[profile] {
		t.Fatal("swtpm policy was not reloaded")
	}
	if err := manager.Setup(t.Context(), options); err != nil {
		t.Fatal(err)
	}
	second, err := os.ReadFile(local)
	if err != nil {
		t.Fatal(err)
	}
	if string(second) != string(first) {
		t.Fatal("setup duplicated the local policy")
	}
	content, err := os.ReadFile(profile)
	if err != nil {
		t.Fatal(err)
	}
	if string(content) != packagedSwtpmProfile {
		t.Fatal("changed the distribution profile")
	}
	loads := 0
	for _, action := range tools.apparmor.Actions() {
		if action.Profile == profile {
			loads++
		}
	}
	if loads != 2 {
		t.Fatalf("swtpm reload count = %d, want 2", loads)
	}
}

func TestSetupSwtpmPolicyDryRunAndAbsentProfile(t *testing.T) {
	for _, apply := range []bool{false, true} {
		root := t.TempDir()
		manager, tools := testSetupManager(t, root, &bytes.Buffer{})
		if !apply {
			if err := os.WriteFile(filepath.Join(root, "etc/apparmor.d/usr.bin.swtpm"), []byte(packagedSwtpmProfile), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		if err := manager.Setup(t.Context(), SetupOptions{Apply: apply, SkipDeps: true, UserID: 1000}); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(root, "etc/apparmor.d/local/usr.bin.swtpm")); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("unexpected local policy: %v", err)
		}
		for _, action := range tools.apparmor.Actions() {
			if strings.HasSuffix(action.Profile, "usr.bin.swtpm") {
				t.Fatal("reloaded absent profile")
			}
		}
	}
}

func TestSetupSwtpmPolicyRejectsUnknownProfile(t *testing.T) {
	root := t.TempDir()
	manager, _ := testSetupManager(t, root, &bytes.Buffer{})
	if err := os.WriteFile(filepath.Join(root, "etc/apparmor.d/usr.bin.swtpm"), []byte("profile custom /usr/bin/swtpm {\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	err := manager.Setup(t.Context(), SetupOptions{Apply: true, SkipDeps: true, UserID: 1000})
	const want = "swtpm AppArmor profile is not supported\n  expected profile: /etc/apparmor.d/usr.bin.swtpm\n  required include: local/usr.bin.swtpm\n  hint: restore the packaged swtpm AppArmor profile and retry host setup"
	if err == nil || err.Error() != want {
		t.Fatalf("Setup error = %v", err)
	}
}

func TestSetupSwtpmPolicyReloadFailurePreservesCause(t *testing.T) {
	root := t.TempDir()
	manager, tools := testSetupManager(t, root, &bytes.Buffer{})
	if err := os.WriteFile(filepath.Join(root, "etc/apparmor.d/usr.bin.swtpm"), []byte(packagedSwtpmProfile), 0o644); err != nil {
		t.Fatal(err)
	}
	tools.apparmor.AddFault(apparmordry.Fault{Occurrence: 2, Err: toolapparmor.ErrPermissionDenied})
	err := manager.Setup(t.Context(), SetupOptions{Apply: true, SkipDeps: true, UserID: 1000})
	if !errors.Is(err, toolapparmor.ErrPermissionDenied) {
		t.Fatalf("Setup error = %v", err)
	}
}

func TestDoctorDetectsMissingSwtpmPolicy(t *testing.T) {
	for _, policy := range []string{"", "# owner /run/user/[0-9]*/vm/*/*/{swtpm.log,swtpm.pid,swtpm.sock} rw,", "owner /run/user/[0-9]*/vm/*/*/{swtpm.log,swtpm.pid,swtpm.sock} rw,"} {
		inspector := testInspector(availableCommands())
		inspector.ReadFile = func(path string) ([]byte, error) {
			if path == "/etc/apparmor.d/usr.bin.swtpm" {
				return []byte(packagedSwtpmProfile), nil
			}
			if policy == "" {
				return nil, os.ErrNotExist
			}
			return []byte(policy), nil
		}
		checks := requireChecks(t, inspector)
		wantReady := strings.HasPrefix(policy, "owner ")
		if Ready(checks) != wantReady {
			t.Fatalf("policy %q: readiness = %v, want %v", policy, Ready(checks), wantReady)
		}
		for _, check := range checks {
			if check.Name == "swtpm-apparmor" && !wantReady && check.Detail != "vmctl runtime permissions missing; run 'sudo vm host setup --apply'" {
				t.Fatalf("check = %+v", check)
			}
		}
	}
}

func TestDoctorSwtpmPolicyAbsenceAndReadFailure(t *testing.T) {
	inspector := testInspector(availableCommands())
	inspector.ReadFile = func(string) ([]byte, error) { return nil, os.ErrNotExist }
	if !Ready(requireChecks(t, inspector)) {
		t.Fatal("absent distribution profile requires no override")
	}
	inspector.ReadFile = func(string) ([]byte, error) { return nil, os.ErrPermission }
	if _, err := inspector.Checks(t.Context()); !errors.Is(err, os.ErrPermission) {
		t.Fatalf("lost inspection failure: %v", err)
	}
}
