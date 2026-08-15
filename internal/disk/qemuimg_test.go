package disk

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/subprocess"
)

func TestCloneCreatesQCOW2Overlay(t *testing.T) {
	var command string
	cloner := QEMUImg{Run: func(_ context.Context, name string, args ...string) error {
		command = name + " " + strings.Join(args, " ")
		return nil
	}}
	destination, err := cloner.Clone(context.Background(), domain.Image{Tag: "base", Format: "raw", DiskPath: "/images/base.raw"}, t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"qemu-img create", "-f qcow2", "-F raw", "-b /images/base.raw", destination} {
		if !strings.Contains(command, want) {
			t.Fatalf("command missing %q: %s", want, command)
		}
	}
}

func TestCloneFailureWritesConfiguredDebugLog(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "debug")
	t.Setenv(subprocess.DebugDirectoryEnvironment, directory)
	t.Setenv("PATH", t.TempDir())
	_, err := NewQEMUImg().Clone(context.Background(), domain.Image{Tag: "base", Format: "qcow2", DiskPath: "/images/base.qcow2"}, t.TempDir())
	var failure *subprocess.Failure
	if !errors.As(err, &failure) || failure.LogPath == "" || !strings.Contains(err.Error(), "debug log: "+failure.LogPath) {
		t.Fatalf("clone error = %v, failure = %#v", err, failure)
	}
	if _, err := os.Stat(failure.LogPath); err != nil {
		t.Fatal(err)
	}
}

func TestCopyCreatesIndependentQCOW2(t *testing.T) {
	var command string
	cloner := QEMUImg{Run: func(_ context.Context, name string, args ...string) error {
		command = name + " " + strings.Join(args, " ")
		return nil
	}}
	destination, err := cloner.Copy(context.Background(), "/machines/source.qcow2", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if want := "qemu-img convert -O qcow2 /machines/source.qcow2 " + destination; command != want {
		t.Fatalf("command = %q, want %q", command, want)
	}
}
