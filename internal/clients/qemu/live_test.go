package qemu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type immediateRunner struct{}

func (immediateRunner) Run(context.Context, string, []*os.File, ...string) error { return nil }

type failingRunner struct{ err error }

func (r failingRunner) Run(context.Context, string, []*os.File, ...string) error { return r.err }

type argumentRunner struct {
	executable string
	arguments  []string
}

func (r *argumentRunner) Run(_ context.Context, executable string, _ []*os.File, arguments ...string) error {
	r.executable = executable
	r.arguments = append([]string(nil), arguments...)
	return nil
}

func TestStartFallsBackToTCGWhenNativeKVMIsUnavailable(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	probeErr := errors.New("KVM device is missing")
	runner := &argumentRunner{}
	var warning error
	client := &Live{
		RuntimeDir: filepath.Join(parent, "vm"), Runner: runner,
		KVMProbe: func() error { return probeErr }, Warn: func(err error) { warning = err },
	}
	_, err := client.Start(t.Context(), StartRequest{ID: "machine-id", Name: "node", Architecture: "host", CPUs: 1, MemoryMiB: 512})
	if err != nil {
		t.Fatal(err)
	}
	if !errors.Is(warning, probeErr) {
		t.Fatalf("fallback warning = %v, want KVM probe error", warning)
	}
	joined := strings.Join(runner.arguments, " ")
	if !strings.Contains(joined, "accel=tcg") || !strings.Contains(joined, "-cpu max") {
		t.Fatalf("fallback QEMU arguments = %q", joined)
	}
}

func TestStartDoesNotProbeKVMForExplicitTCG(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	client := &Live{
		RuntimeDir: filepath.Join(parent, "vm"), Runner: &argumentRunner{},
		KVMProbe: func() error { t.Fatal("KVM probe called for explicit TCG"); return nil },
	}
	_, err := client.Start(t.Context(), StartRequest{ID: "machine-id", Name: "node", Architecture: "host", MachineType: "q35,accel=tcg", CPUs: 1, MemoryMiB: 512})
	if err != nil {
		t.Fatal(err)
	}
}

func TestStartReturnsRunnerFailureEvenWhenSerialLogExists(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("QEMU launcher failed")
	client := &Live{
		RuntimeDir: filepath.Join(parent, "vm"), Runner: failingRunner{err: cause},
		Stat: func(string) (os.FileInfo, error) { return nil, nil },
	}
	_, err := client.Start(t.Context(), StartRequest{ID: "machine-id", Architecture: "x86_64", WaitForCloudInit: true})
	if !errors.Is(err, cause) {
		t.Fatalf("Start() error = %v, want runner failure", err)
	}
}

func TestStartReportsSerialLogInspectionFailure(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	inspectionErr := errors.New("console metadata unavailable")
	client := &Live{
		RuntimeDir: filepath.Join(parent, "vm"), Runner: immediateRunner{},
		Stat: func(string) (os.FileInfo, error) { return nil, inspectionErr },
	}
	_, err := client.Start(t.Context(), StartRequest{
		ID: "machine-id", Architecture: "x86_64", WaitForCloudInit: true,
	})
	if !errors.Is(err, inspectionErr) {
		t.Fatalf("Start error = %v, want console inspection failure", err)
	}
	if got, want := err.Error(), "start qemu-system-x86_64: inspect serial console log: console metadata unavailable"; got != want {
		t.Fatalf("Start error = %q, want %q", got, want)
	}
}
