package build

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

type recordedPackerRun struct {
	dir  string
	args []string
}

func TestPackerFailureStreamsAndWritesConfiguredDebugLog(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, Entrypoint), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	debugDirectory := filepath.Join(t.TempDir(), "debug")
	t.Setenv(subprocess.DebugDirectoryEnvironment, debugDirectory)
	t.Setenv("PATH", t.TempDir())
	_, err := (Packer{Runner: ExecRunner{}}).Build(context.Background(), dir, nil)
	var failure *subprocess.Failure
	if !errors.As(err, &failure) || failure.LogPath == "" || !strings.Contains(err.Error(), "debug log: "+failure.LogPath) {
		t.Fatalf("build error = %v, failure = %#v", err, failure)
	}
	data, readErr := os.ReadFile(failure.LogPath)
	if readErr != nil || !strings.Contains(string(data), "operation: packer init") || strings.Contains(string(data), "PKR_VAR_") {
		t.Fatalf("debug log = %q, %v", data, readErr)
	}
}

func TestPackerRunnerStreamsFailureWhileCapturingDebugLog(t *testing.T) {
	debugDirectory := filepath.Join(t.TempDir(), "debug")
	t.Setenv(subprocess.DebugDirectoryEnvironment, debugDirectory)
	var stdout, stderr bytes.Buffer
	runner := ExecRunner{Stdout: &stdout, Stderr: &stderr}
	err := runner.Run(context.Background(), t.TempDir(), nil, "sh", "-c", "printf packer-out; printf packer-err >&2; exit 3")
	if err == nil || stdout.String() != "packer-out" || stderr.String() != "packer-err" {
		t.Fatalf("streamed output/error = %q, %q, %v", stdout.String(), stderr.String(), err)
	}
	var failure *subprocess.Failure
	if !errors.As(err, &failure) || failure.LogPath == "" {
		t.Fatal(err)
	}
	data, readErr := os.ReadFile(failure.LogPath)
	if text := string(data); readErr != nil || !strings.Contains(text, "packer-out") || !strings.Contains(text, "packer-err") {
		t.Fatalf("debug log = %q, %v", data, readErr)
	}
}

type recordingPackerRunner struct {
	runs []recordedPackerRun
}

func (r *recordingPackerRunner) Run(_ context.Context, dir string, _ []string, executable string, args ...string) error {
	r.runs = append(r.runs, recordedPackerRun{dir: dir, args: append([]string{executable}, args...)})
	return nil
}

func TestPackerBuildUsesDirectoryEntrypoint(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, Entrypoint), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	manifest := []byte(`{"builds":[{"artifact_id":"disk.qcow2"}]}`)
	if err := os.WriteFile(filepath.Join(dir, "packer-manifest.json"), manifest, 0o600); err != nil {
		t.Fatal(err)
	}
	runner := &recordingPackerRunner{}
	image, err := (Packer{Runner: runner}).Build(context.Background(), dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		t.Fatal(err)
	}
	want := []recordedPackerRun{
		{dir: absDir, args: []string{"packer", "init", Entrypoint}},
		{dir: absDir, args: []string{"packer", "build", "-force", Entrypoint}},
	}
	if !reflect.DeepEqual(runner.runs, want) {
		t.Fatalf("runs = %#v, want %#v", runner.runs, want)
	}
	if image.DiskPath != filepath.Join(absDir, "disk.qcow2") {
		t.Fatalf("disk path = %q", image.DiskPath)
	}
}

func TestPackerBuildRequiresConventionalEntrypoint(t *testing.T) {
	_, err := (Packer{Runner: &recordingPackerRunner{}}).Build(context.Background(), t.TempDir(), nil)
	if err == nil || !strings.Contains(err.Error(), Entrypoint) {
		t.Fatalf("error = %v", err)
	}
}

func TestReadManifestUsesLastRunAndCustomMetadata(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "packer-manifest.json")
	data := []byte(`{
  "last_run_uuid": "new",
  "builds": [
    {"packer_run_uuid":"old", "artifact_id":"old.qcow2"},
    {"packer_run_uuid":"new", "artifact_id":"ignored", "custom_data": {
      "vm.disk_path":"output/workload.qcow2", "vm.arch":"x86_64",
      "vm.cpus":"1", "vm.memory_mib":"1024", "vm.boot_once":"network"
    }}
  ]
}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	image, err := ReadManifest(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	if image.DiskPath != filepath.Join(dir, "output/workload.qcow2") || !image.BootOnceNetwork || image.MemoryMiB != 1024 {
		t.Fatalf("unexpected image: %#v", image)
	}
}

func TestReadManifestDecodesProbeMetadata(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "packer-manifest.json")
	data := []byte(`{"last_run_uuid":"run","builds":[{"packer_run_uuid":"run","artifact_id":"disk.qcow2","custom_data":{"vm.probes":"{\"version\":1,\"readiness\":{\"provider\":\"http\",\"port\":8080}}"}}]}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	image, err := ReadManifest(path, dir)
	if err != nil {
		t.Fatal(err)
	}
	if image.Probes == nil || image.Probes.Readiness.Provider != "http" || image.SSHUser != "" {
		t.Fatalf("image = %#v", image)
	}
}

func TestReadManifestRejectsMalformedProbeMetadataAtomically(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "packer-manifest.json")
	data := []byte(`{"builds":[{"artifact_id":"disk.qcow2","custom_data":{"vm.probes":"{bad"}}]}`)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := ReadManifest(path, dir)
	if err == nil || !strings.Contains(err.Error(), "vm.probes") {
		t.Fatalf("error = %v", err)
	}
}

func TestPackerEnvironmentIsDeterministic(t *testing.T) {
	got := packerEnvironment(map[string]string{"z": "last", "a": "first"})
	if len(got) != 2 || got[0] != "PKR_VAR_a=first" || got[1] != "PKR_VAR_z=last" {
		t.Fatalf("environment = %#v", got)
	}
}
