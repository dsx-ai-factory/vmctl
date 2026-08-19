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

func TestStartReportsCloudInitSocketInspectionFailure(t *testing.T) {
	parent := t.TempDir()
	if err := os.Chmod(parent, 0o700); err != nil {
		t.Fatal(err)
	}
	inspectionErr := errors.New("socket metadata unavailable")
	client := &Live{
		RuntimeDir: filepath.Join(parent, "vm"), Runner: immediateRunner{},
		Stat: func(string) (os.FileInfo, error) { return nil, inspectionErr },
	}
	_, err := client.Start(t.Context(), StartRequest{
		ID: "machine-id", Architecture: "x86_64", CloudInitSerial: true, WaitForCloudInit: true,
	})
	if !errors.Is(err, inspectionErr) {
		t.Fatalf("Start error = %v, want socket inspection failure", err)
	}
	if got, want := err.Error(), "start qemu-system-x86_64: inspect cloud-init serial socket: socket metadata unavailable"; got != want {
		t.Fatalf("Start error = %q, want %q", got, want)
	}
}
