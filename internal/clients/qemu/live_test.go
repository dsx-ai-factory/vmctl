package qemu

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

type immediateRunner struct{}

func (immediateRunner) Run(context.Context, string, []*os.File, ...string) error { return nil }

type failingRunner struct{ err error }

func (r failingRunner) Run(context.Context, string, []*os.File, ...string) error { return r.err }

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
