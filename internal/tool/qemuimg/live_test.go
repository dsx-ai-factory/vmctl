package qemuimg

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/subprocess"
)

type recordingRunner struct {
	specs []subprocess.Spec
	err   error
}

func (r *recordingRunner) Run(_ context.Context, spec subprocess.Spec) error {
	r.specs = append(r.specs, spec)
	return r.err
}

func TestLiveBuildsOverlayCommand(t *testing.T) {
	runner := &recordingRunner{}
	client := &Live{runner: runner}
	request := OverlayRequest{BackingPath: "/images/base.raw", BackingFormat: "raw", Destination: "/machines/node/disk.qcow2", Format: "qcow2"}
	if err := client.CreateOverlay(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	want := subprocess.Spec{Operation: "qemu-img create", Executable: "qemu-img", Arguments: []string{
		"create", "-f", "qcow2", "-F", "raw", "-b", "/images/base.raw", "/machines/node/disk.qcow2",
	}}
	if len(runner.specs) != 1 || !reflect.DeepEqual(runner.specs[0], want) {
		t.Fatalf("specs = %#v, want %#v", runner.specs, want)
	}
}

func TestLiveBuildsConvertCommand(t *testing.T) {
	runner := &recordingRunner{}
	client := &Live{runner: runner}
	request := ConvertRequest{Source: "/machines/source.qcow2", Destination: "/machines/copy/disk.qcow2", Format: "qcow2"}
	if err := client.Convert(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	want := subprocess.Spec{Operation: "qemu-img convert", Executable: "qemu-img", Arguments: []string{
		"convert", "-O", "qcow2", "/machines/source.qcow2", "/machines/copy/disk.qcow2",
	}}
	if len(runner.specs) != 1 || !reflect.DeepEqual(runner.specs[0], want) {
		t.Fatalf("specs = %#v, want %#v", runner.specs, want)
	}
}

func TestLiveClassifiesMissingExecutableAndPreservesDebugArtifact(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "debug")
	t.Setenv(subprocess.DebugDirectoryEnvironment, directory)
	t.Setenv("PATH", t.TempDir())
	err := NewLive().CreateOverlay(t.Context(), OverlayRequest{
		BackingPath: "/images/base.qcow2", BackingFormat: "qcow2",
		Destination: filepath.Join(t.TempDir(), "disk.qcow2"), Format: "qcow2",
	})
	if !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("error = %v, want ErrNotInstalled", err)
	}
	var failure *subprocess.Failure
	if !errors.As(err, &failure) || failure.LogPath == "" {
		t.Fatalf("error = %v, failure = %#v", err, failure)
	}
	if _, err := os.Stat(failure.LogPath); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(failure.LogPath, "qemu-img-create") {
		t.Fatalf("debug log = %q", failure.LogPath)
	}
}
