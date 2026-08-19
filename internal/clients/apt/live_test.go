package apt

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

type recordingRunner struct{ specs []subprocess.Spec }

func (r *recordingRunner) Run(_ context.Context, spec subprocess.Spec) error {
	r.specs = append(r.specs, spec)
	return nil
}

func TestLiveConstructsUpdateAndInstall(t *testing.T) {
	runner := &recordingRunner{}
	client := &Live{runner: runner}
	if err := client.Update(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := client.Install(t.Context(), []string{"qemu-utils", "iproute2"}); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"update"}, {"install", "-y", "qemu-utils", "iproute2"}}
	if len(runner.specs) != 2 {
		t.Fatalf("specs = %#v", runner.specs)
	}
	for index, spec := range runner.specs {
		if spec.Executable != "apt-get" || !reflect.DeepEqual(spec.Arguments, want[index]) {
			t.Fatalf("spec %d = %#v", index, spec)
		}
	}
}

func TestLiveFailurePreservesDebugArtifact(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "debug")
	t.Setenv(subprocess.DebugDirectoryEnvironment, directory)
	t.Setenv("PATH", t.TempDir())
	err := NewLive(nil, nil).Update(t.Context())
	var typed *Error
	var failure *subprocess.Failure
	if !errors.As(err, &typed) || typed.Operation != OperationUpdate || !errors.As(err, &failure) || failure.LogPath == "" {
		t.Fatalf("error = %v, typed = %#v, failure = %#v", err, typed, failure)
	}
	data, readErr := os.ReadFile(failure.LogPath)
	if readErr != nil || !strings.Contains(string(data), "operation: update host package metadata") {
		t.Fatalf("debug log = %q, %v", data, readErr)
	}
}
