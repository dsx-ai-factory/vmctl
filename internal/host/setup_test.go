package host

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/diagnostic"
	acldry "github.com/awrenn/vm/internal/clients/acl/dryrun"
	apparmordry "github.com/awrenn/vm/internal/clients/apparmor/dryrun"
	"github.com/awrenn/vm/internal/clients/apt"
	aptdry "github.com/awrenn/vm/internal/clients/apt/dryrun"
	moduledry "github.com/awrenn/vm/internal/clients/module/dryrun"
	udevdry "github.com/awrenn/vm/internal/clients/udev/dryrun"
)

type setupTools struct {
	apt      *aptdry.Client
	apparmor *apparmordry.Client
	udev     *udevdry.Client
	modules  *moduledry.Client
	acl      *acldry.Client
}

type hostFailWriter struct{ err error }

func (w hostFailWriter) Write([]byte) (int, error) { return 0, w.err }

func testSetupManager(t *testing.T, root string, stdout *bytes.Buffer) (*SetupManager, setupTools) {
	t.Helper()
	executable := filepath.Join(t.TempDir(), "vm")
	if err := os.WriteFile(executable, []byte("test-vm-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	tools := setupTools{apt: aptdry.New(), apparmor: apparmordry.New(), udev: udevdry.New(), modules: moduledry.New(), acl: acldry.New()}
	manager := &SetupManager{
		Stdout: stdout, Stderr: &bytes.Buffer{},
		Apt: tools.apt, AppArmor: tools.apparmor, Udev: tools.udev, Modules: tools.modules, ACL: tools.acl,
		GOOS: "linux", GOARCH: "amd64", Root: root,
		Executable:   func() (string, error) { return executable, nil },
		EffectiveUID: func() int { return 0 }, RealUID: func() int { return 0 },
		Getenv: func(name string) string {
			if name == "SUDO_UID" {
				return "1000"
			}
			return ""
		},
		Stat: os.Stat,
	}
	return manager, tools
}

func TestDependenciesReportDoesNotMutate(t *testing.T) {
	var stdout bytes.Buffer
	manager, tools := testSetupManager(t, t.TempDir(), &stdout)
	if err := manager.Dependencies(t.Context(), false, false); err != nil {
		t.Fatal(err)
	}
	if len(tools.apt.Actions()) != 0 || !strings.Contains(stdout.String(), "wireguard-tools") || !strings.Contains(stdout.String(), "No changes made") {
		t.Fatalf("actions = %#v, output = %q", tools.apt.Actions(), stdout.String())
	}
}

func TestDependenciesReportsOutputFailure(t *testing.T) {
	var stdout bytes.Buffer
	manager, tools := testSetupManager(t, t.TempDir(), &stdout)
	cause := errors.New("closed output")
	manager.Stdout = hostFailWriter{err: cause}

	err := manager.Dependencies(t.Context(), false, false)
	if !errors.Is(err, cause) || !diagnostic.IsCode(err, diagnostic.CodeUnavailable) {
		t.Fatalf("Dependencies() error = %v", err)
	}
	if got, want := err.Error(), "host setup output could not be written\n  stream: standard output"; got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	if len(tools.apt.Actions()) != 0 {
		t.Fatalf("apt actions = %#v, want none", tools.apt.Actions())
	}
}

func TestSetupDoesNotTreatDeviceInspectionFailureAsAbsence(t *testing.T) {
	var stdout bytes.Buffer
	manager, tools := testSetupManager(t, t.TempDir(), &stdout)
	inspectionErr := errors.New("device metadata unavailable")
	manager.Stat = func(path string) (os.FileInfo, error) {
		if strings.HasSuffix(path, "/dev/kvm") {
			return nil, inspectionErr
		}
		return nil, os.ErrNotExist
	}

	err := manager.Setup(t.Context(), SetupOptions{Apply: true})
	if !errors.Is(err, inspectionErr) {
		t.Fatalf("Setup error = %v, want device inspection failure", err)
	}
	want := "VM device could not be inspected\n" +
		"  expected path: /dev/kvm\n" +
		"  reason: filesystem operation failed\n" +
		"  hint: inspect the path ownership and permissions before retrying"
	if got := err.Error(); got != want {
		t.Fatalf("Setup error = %q, want %q", got, want)
	}
	if len(tools.acl.Actions()) != 0 {
		t.Fatalf("ACL actions = %#v, want none", tools.acl.Actions())
	}
}

func TestDependenciesInstallUsesAptSemantics(t *testing.T) {
	var stdout bytes.Buffer
	manager, tools := testSetupManager(t, t.TempDir(), &stdout)
	if err := manager.Dependencies(t.Context(), true, true); err != nil {
		t.Fatal(err)
	}
	actions := tools.apt.Actions()
	if len(actions) != 2 || actions[0].Operation != apt.OperationUpdate || actions[1].Operation != apt.OperationInstall {
		t.Fatalf("apt actions = %#v", actions)
	}
	installed := tools.apt.Installed()
	for _, name := range []string{"wireguard-tools", "xorriso"} {
		if !installed[name] {
			t.Fatalf("installed packages missing %q: %#v", name, installed)
		}
	}
}

func TestDependenciesInstallRequiresRoot(t *testing.T) {
	var stdout bytes.Buffer
	manager, tools := testSetupManager(t, t.TempDir(), &stdout)
	manager.EffectiveUID = func() int { return 1000 }
	manager.RealUID = func() int { return 1000 }
	err := manager.Dependencies(t.Context(), true, false)
	if err == nil || !strings.Contains(err.Error(), "sudo") || len(tools.apt.Actions()) != 0 {
		t.Fatalf("Dependencies error = %v, actions = %#v", err, tools.apt.Actions())
	}
}

func TestDependenciesStopAfterInjectedUpdateFailure(t *testing.T) {
	var stdout bytes.Buffer
	manager, tools := testSetupManager(t, t.TempDir(), &stdout)
	cause := errors.New("repository unavailable")
	tools.apt.AddFault(aptdry.Fault{Operation: apt.OperationUpdate, Point: aptdry.BeforeEffect, Err: cause})
	err := manager.Dependencies(t.Context(), true, false)
	if !errors.Is(err, cause) || tools.apt.Updated() || len(tools.apt.Actions()) != 1 || len(tools.apt.Installed()) != 0 {
		t.Fatalf("error/effects = %v, updated %v, actions %#v, installed %#v", err, tools.apt.Updated(), tools.apt.Actions(), tools.apt.Installed())
	}
}

func TestProductionSetupInstallsCurrentBinaryAndAppliesPolicies(t *testing.T) {
	root := t.TempDir()
	for _, path := range []string{"dev/kvm", "dev/vhost-vsock"} {
		full := filepath.Join(root, path)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var stdout bytes.Buffer
	manager, tools := testSetupManager(t, root, &stdout)
	if err := manager.Setup(t.Context(), SetupOptions{Apply: true, SkipDeps: true}); err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(filepath.Join(root, "usr/local/bin/vm"))
	if err != nil || string(binary) != "test-vm-binary" {
		t.Fatalf("installed binary = %q, %v", binary, err)
	}
	profilePath := filepath.Join(root, "etc/apparmor.d/usr.local.bin.vm")
	profile, err := os.ReadFile(profilePath)
	if err != nil || !strings.Contains(string(profile), `profile usr.local.bin.vm "/usr/local/bin/vm"`) {
		t.Fatalf("AppArmor profile = %q, %v", profile, err)
	}
	rule, err := os.ReadFile(filepath.Join(root, "etc/udev/rules.d/70-vm-uaccess-1000.rules"))
	if err != nil || strings.Contains(string(rule), "@VM_UID@") || !strings.Contains(string(rule), "u:1000:rw") {
		t.Fatalf("udev rule = %q, %v", rule, err)
	}
	if !tools.apparmor.Loaded()[profilePath] || tools.udev.Reloads() != 1 || !tools.modules.Loaded()["vhost_vsock"] {
		t.Fatalf("host effects = AppArmor %#v, udev %d, modules %#v", tools.apparmor.Loaded(), tools.udev.Reloads(), tools.modules.Loaded())
	}
	grants := tools.acl.Grants()
	if len(grants) != 1 || grants[0].UserID != 1000 || len(grants[0].Paths) != 2 {
		t.Fatalf("ACL grants = %#v", grants)
	}
}

func TestSetupPreservesAmbiguousAppArmorEffectAndStops(t *testing.T) {
	root := t.TempDir()
	var stdout bytes.Buffer
	manager, tools := testSetupManager(t, root, &stdout)
	cause := errors.New("reload result unavailable")
	tools.apparmor.AddFault(apparmordry.Fault{Point: apparmordry.AfterEffect, Err: cause})
	err := manager.Setup(t.Context(), SetupOptions{Apply: true, Development: true, SkipDeps: true})
	profilePath := filepath.Join(root, "etc/apparmor.d/vm-dev")
	if !errors.Is(err, cause) || !tools.apparmor.Loaded()[profilePath] || tools.udev.Reloads() != 0 || len(tools.acl.Grants()) != 0 {
		t.Fatalf("error/effects = %v, AppArmor %#v, udev %d, ACL %#v", err, tools.apparmor.Loaded(), tools.udev.Reloads(), tools.acl.Grants())
	}
}

func TestDevelopmentSetupAuthorizesExactExecutableWithoutInstalling(t *testing.T) {
	root := t.TempDir()
	var stdout bytes.Buffer
	manager, _ := testSetupManager(t, root, &stdout)
	executable, _ := manager.Executable()
	if err := manager.Setup(t.Context(), SetupOptions{Apply: true, Development: true, SkipDeps: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(root, "usr/local/bin/vm")); !os.IsNotExist(err) {
		t.Fatalf("development setup installed production binary: %v", err)
	}
	profile, err := os.ReadFile(filepath.Join(root, "etc/apparmor.d/vm-dev"))
	if err != nil || !strings.Contains(string(profile), fmt.Sprintf(`profile vm-dev "%s"`, executable)) {
		t.Fatalf("development AppArmor profile = %q, %v", profile, err)
	}
}
