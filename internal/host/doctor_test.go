package host

import (
	"errors"
	"os"
	"testing"
)

func TestInspectorAndReadiness(t *testing.T) {
	inspector := Inspector{
		GOOS: "linux",
		LookPath: func(name string) (string, error) {
			if name == "packer" || name == "passt" {
				return "", errors.New("missing optional tool")
			}
			return "/usr/bin/" + name, nil
		},
		Stat:   func(string) (os.FileInfo, error) { return nil, nil },
		Access: func(string, uint32) error { return nil },
	}
	checks := inspector.Checks()
	if !Ready(checks) {
		t.Fatal("optional missing tools made host unready")
	}
	for _, check := range checks {
		if check.Name == "passt" && check.Required {
			t.Fatal("passt should be optional for base lifecycle")
		}
	}
}

func TestRootlessNamespaceToolsAreRequired(t *testing.T) {
	inspector := Inspector{
		GOOS: "linux",
		LookPath: func(name string) (string, error) {
			if name == "unshare" {
				return "", errors.New("missing")
			}
			return "/usr/bin/" + name, nil
		},
		Stat:   func(string) (os.FileInfo, error) { return nil, nil },
		Access: func(string, uint32) error { return nil },
	}
	if Ready(inspector.Checks()) {
		t.Fatal("host without unshare should not be ready")
	}
}

func TestInaccessibleDeviceIsNotReady(t *testing.T) {
	inspector := Inspector{
		GOOS:     "linux",
		LookPath: func(name string) (string, error) { return "/usr/bin/" + name, nil },
		Stat:     func(string) (os.FileInfo, error) { return nil, nil },
		Access: func(path string, _ uint32) error {
			if path == "/dev/vhost-vsock" {
				return errors.New("permission denied")
			}
			return nil
		},
	}
	if Ready(inspector.Checks()) {
		t.Fatal("inaccessible vsock device should make host unready")
	}
}

func TestMissingRequiredToolIsNotReady(t *testing.T) {
	inspector := Inspector{
		GOOS:     "linux",
		LookPath: func(string) (string, error) { return "", errors.New("missing") },
		Stat:     func(string) (os.FileInfo, error) { return nil, nil },
		Access:   func(string, uint32) error { return nil },
	}
	if Ready(inspector.Checks()) {
		t.Fatal("missing QEMU tools should make host unready")
	}
}
