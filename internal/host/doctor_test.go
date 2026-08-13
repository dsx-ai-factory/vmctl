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
		Stat: func(string) (os.FileInfo, error) { return nil, nil },
	}
	checks := inspector.Checks()
	if !Ready(checks) {
		t.Fatal("optional missing tools made host unready")
	}
	if checks[len(checks)-1].Required {
		t.Fatal("passt should be optional for base lifecycle")
	}
}

func TestMissingRequiredToolIsNotReady(t *testing.T) {
	inspector := Inspector{
		GOOS:     "linux",
		LookPath: func(string) (string, error) { return "", errors.New("missing") },
		Stat:     func(string) (os.FileInfo, error) { return nil, nil },
	}
	if Ready(inspector.Checks()) {
		t.Fatal("missing QEMU tools should make host unready")
	}
}
