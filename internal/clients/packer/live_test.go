package packer

import (
	"bytes"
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
	errAt int
	err   error
}

func (r *recordingRunner) Run(_ context.Context, spec subprocess.Spec) error {
	r.specs = append(r.specs, spec)
	if r.errAt == len(r.specs) {
		return r.err
	}
	return nil
}

func TestLiveBuildsExactCommandsAndEnvironment(t *testing.T) {
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, ManifestName), []byte(`{"last_run_uuid":"run","builds":[{"packer_run_uuid":"run","custom_data":{"vm.disk_path":"disk.qcow2"}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	runner := &recordingRunner{}
	client := &Live{stdout: &stdout, stderr: &stderr, runner: runner}
	artifact, err := client.Build(t.Context(), BuildRequest{Directory: directory, Variables: map[string]string{"z": "last", "a": "first"}})
	if err != nil {
		t.Fatal(err)
	}
	want := []subprocess.Spec{
		{Operation: "packer init", Executable: "packer", Arguments: []string{"init", Entrypoint}, Directory: directory, Environment: []string{"PKR_VAR_a=first", "PKR_VAR_z=last"}, Stdout: &stdout, Stderr: &stderr},
		{Operation: "packer build", Executable: "packer", Arguments: []string{"build", "-force", Entrypoint}, Directory: directory, Environment: []string{"PKR_VAR_a=first", "PKR_VAR_z=last"}, Stdout: &stdout, Stderr: &stderr},
	}
	if !reflect.DeepEqual(runner.specs, want) {
		t.Fatalf("specs = %#v, want %#v", runner.specs, want)
	}
	if artifact.DiskPath != filepath.Join(directory, "disk.qcow2") {
		t.Fatalf("artifact = %#v", artifact)
	}
}

func TestLiveClassifiesBuildStage(t *testing.T) {
	cause := errors.New("template rejected")
	runner := &recordingRunner{errAt: 2, err: cause}
	_, err := (&Live{runner: runner}).Build(t.Context(), BuildRequest{Directory: t.TempDir()})
	var command *CommandError
	if !errors.As(err, &command) || command.Stage != StageBuild || !errors.Is(err, cause) {
		t.Fatalf("error = %v, command = %#v", err, command)
	}
}

func TestLiveClassifiesMissingExecutableAndPreservesDebugArtifact(t *testing.T) {
	directory := t.TempDir()
	debugDirectory := filepath.Join(t.TempDir(), "debug")
	t.Setenv(subprocess.DebugDirectoryEnvironment, debugDirectory)
	t.Setenv("PATH", t.TempDir())
	_, err := NewLive(nil, nil).Build(t.Context(), BuildRequest{Directory: directory})
	if !errors.Is(err, ErrNotInstalled) {
		t.Fatalf("error = %v, want ErrNotInstalled", err)
	}
	var failure *subprocess.Failure
	if !errors.As(err, &failure) || failure.LogPath == "" {
		t.Fatalf("error = %v, failure = %#v", err, failure)
	}
	data, readErr := os.ReadFile(failure.LogPath)
	if readErr != nil || !strings.Contains(string(data), "operation: packer init") || strings.Contains(string(data), "PKR_VAR_") {
		t.Fatalf("debug log = %q, %v", data, readErr)
	}
}
