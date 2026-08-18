package host

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/awrenn/vm/internal/diagnostic"
)

func TestInspectorAndReadiness(t *testing.T) {
	inspector := Inspector{
		GOOS: "linux",
		LookPath: func(name string) (string, error) {
			if name == "packer" {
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

func TestReadinessServiceReturnsReport(t *testing.T) {
	service := ReadinessService{Inspector: Inspector{
		GOOS: "linux",
		LookPath: func(name string) (string, error) {
			if name == "packer" {
				return "", errors.New("missing optional tool")
			}
			return "/usr/bin/" + name, nil
		},
		Stat:   func(string) (os.FileInfo, error) { return nil, nil },
		Access: func(string, uint32) error { return nil },
	}}
	report, err := service.Inspect(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !report.Ready || len(report.Checks) != 11 || report.Checks[len(report.Checks)-1].Name != "packer" || report.Checks[len(report.Checks)-1].OK {
		t.Fatalf("readiness report = %#v", report)
	}
}

func TestReadinessServiceReportsMissingRequirementsExactly(t *testing.T) {
	service := ReadinessService{Inspector: Inspector{
		GOOS:     "linux",
		LookPath: func(string) (string, error) { return "", errors.New("missing") },
		Stat:     func(string) (os.FileInfo, error) { return nil, nil },
		Access:   func(string, uint32) error { return nil },
	}}
	report, err := service.Inspect(context.Background())
	const want = "host is not ready\n  required components: one or more checks shown above are missing\n  hint: install the required components and run 'vm doctor' again"
	if report.Ready || len(report.Checks) == 0 || err == nil || err.Error() != want {
		t.Fatalf("Inspect() = %#v, %q, want error %q", report, err, want)
	}
	var structured *diagnostic.Error
	if !errors.As(err, &structured) || structured.Code != diagnostic.CodeUnavailable {
		t.Fatalf("Inspect() diagnostic = %#v", structured)
	}
}

func TestReadinessServiceHonorsCanceledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := NewReadinessService().Inspect(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Inspect() error = %v", err)
	}
}
