package host

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/subprocess"
)

type setupRecordingRunner struct {
	commands []string
	err      error
}

func (r *setupRecordingRunner) Run(_ context.Context, name string, args ...string) error {
	r.commands = append(r.commands, name+" "+strings.Join(args, " "))
	return r.err
}

func testSetupManager(t *testing.T, root string, runner SetupRunner, stdout *bytes.Buffer) *SetupManager {
	t.Helper()
	executable := filepath.Join(t.TempDir(), "vm")
	if err := os.WriteFile(executable, []byte("test-vm-binary"), 0o755); err != nil {
		t.Fatal(err)
	}
	return &SetupManager{
		Stdout: stdout, Stderr: &bytes.Buffer{}, Runner: runner,
		GOOS: "linux", GOARCH: "amd64", Root: root,
		Executable:   func() (string, error) { return executable, nil },
		EffectiveUID: func() int { return 0 }, RealUID: func() int { return 0 },
		Getenv: func(name string) string {
			if name == "SUDO_UID" {
				return "1000"
			}
			return ""
		},
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		Stat:     os.Stat,
	}
}

func TestDependenciesReportDoesNotMutate(t *testing.T) {
	var stdout bytes.Buffer
	runner := &setupRecordingRunner{}
	manager := testSetupManager(t, t.TempDir(), runner, &stdout)
	if err := manager.Dependencies(context.Background(), false, false); err != nil {
		t.Fatal(err)
	}
	if len(runner.commands) != 0 || !strings.Contains(stdout.String(), "wireguard-tools") || !strings.Contains(stdout.String(), "No changes made") {
		t.Fatalf("commands = %#v, output = %q", runner.commands, stdout.String())
	}
}

func TestHostSetupCommandFailureWritesConfiguredDebugLog(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "debug")
	t.Setenv(subprocess.DebugDirectoryEnvironment, directory)
	err := (StreamingRunner{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}}).Run(context.Background(), filepath.Join(t.TempDir(), "missing-host-tool"))
	var failure *subprocess.Failure
	if !errors.As(err, &failure) || failure.LogPath == "" {
		t.Fatalf("host command error = %v, failure = %#v", err, failure)
	}
	data, readErr := os.ReadFile(failure.LogPath)
	if readErr != nil || !strings.Contains(string(data), "operation: host setup command") {
		t.Fatalf("debug log = %q, %v", data, readErr)
	}
}

func TestDependenciesInstallUsesAptExplicitly(t *testing.T) {
	var stdout bytes.Buffer
	runner := &setupRecordingRunner{}
	manager := testSetupManager(t, t.TempDir(), runner, &stdout)
	if err := manager.Dependencies(context.Background(), true, true); err != nil {
		t.Fatal(err)
	}
	commands := strings.Join(runner.commands, "\n")
	if !strings.Contains(commands, "apt-get update") || !strings.Contains(commands, "apt-get install -y") || !strings.Contains(commands, "wireguard-tools") || !strings.Contains(commands, "xorriso") {
		t.Fatalf("dependency commands:\n%s", commands)
	}
}

func TestDependenciesInstallRequiresRoot(t *testing.T) {
	var stdout bytes.Buffer
	runner := &setupRecordingRunner{}
	manager := testSetupManager(t, t.TempDir(), runner, &stdout)
	manager.EffectiveUID = func() int { return 1000 }
	manager.RealUID = func() int { return 1000 }
	err := manager.Dependencies(context.Background(), true, false)
	if err == nil || !strings.Contains(err.Error(), "sudo") || len(runner.commands) != 0 {
		t.Fatalf("Dependencies error = %v, commands = %#v", err, runner.commands)
	}
}

func TestProductionSetupInstallsCurrentBinaryAndPolicies(t *testing.T) {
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
	runner := &setupRecordingRunner{}
	manager := testSetupManager(t, root, runner, &stdout)
	if err := manager.Setup(context.Background(), SetupOptions{Apply: true, SkipDeps: true}); err != nil {
		t.Fatal(err)
	}
	binary, err := os.ReadFile(filepath.Join(root, "usr/local/bin/vm"))
	if err != nil || string(binary) != "test-vm-binary" {
		t.Fatalf("installed binary = %q, %v", binary, err)
	}
	profile, err := os.ReadFile(filepath.Join(root, "etc/apparmor.d/usr.local.bin.vm"))
	if err != nil || !strings.Contains(string(profile), `profile usr.local.bin.vm "/usr/local/bin/vm"`) {
		t.Fatalf("AppArmor profile = %q, %v", profile, err)
	}
	rule, err := os.ReadFile(filepath.Join(root, "etc/udev/rules.d/70-vm-uaccess-1000.rules"))
	if err != nil || strings.Contains(string(rule), "@VM_UID@") || !strings.Contains(string(rule), "u:1000:rw") {
		t.Fatalf("udev rule = %q, %v", rule, err)
	}
	commands := strings.Join(runner.commands, "\n")
	for _, expected := range []string{"apparmor_parser -r", "udevadm control --reload-rules", "modprobe vhost_vsock", "setfacl -m u:1000:rw"} {
		if !strings.Contains(commands, expected) {
			t.Fatalf("setup commands missing %q:\n%s", expected, commands)
		}
	}
}

func TestDevelopmentSetupAuthorizesExactExecutableWithoutInstalling(t *testing.T) {
	root := t.TempDir()
	var stdout bytes.Buffer
	runner := &setupRecordingRunner{}
	manager := testSetupManager(t, root, runner, &stdout)
	executable, _ := manager.Executable()
	if err := manager.Setup(context.Background(), SetupOptions{Apply: true, Development: true, SkipDeps: true}); err != nil {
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
