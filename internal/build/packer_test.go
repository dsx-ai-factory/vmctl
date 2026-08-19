package build

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	toolpacker "github.com/awrenn/vm/internal/clients/packer"
	packerdry "github.com/awrenn/vm/internal/clients/packer/dryrun"
)

func buildDirectory(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	if err := os.WriteFile(filepath.Join(directory, Entrypoint), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return directory
}

func TestPackerBuildMapsArtifactAndSemanticRequest(t *testing.T) {
	directory := buildDirectory(t)
	artifact := toolpacker.Artifact{
		Source: "/build/packer-manifest.json", DiskPath: "/output/disk.qcow2",
		Format: "qcow2", Architecture: "aarch64", CPUs: 4, MemoryMiB: 4096,
		BootOnceNetwork: true, SSHUser: "ubuntu",
	}
	client := packerdry.New(artifact)
	variables := map[string]string{"release": "stable"}
	image, err := NewPackerWithClient(client).Build(t.Context(), directory, variables)
	if err != nil {
		t.Fatal(err)
	}
	if image.DiskPath != artifact.DiskPath || image.Arch != artifact.Architecture || image.CPUs != 4 || image.MemoryMiB != 4096 || !image.BootOnceNetwork || image.SSHUser != "ubuntu" {
		t.Fatalf("image = %#v", image)
	}
	absDirectory, err := filepath.Abs(directory)
	if err != nil {
		t.Fatal(err)
	}
	actions := client.Actions()
	want := toolpacker.BuildRequest{Directory: absDirectory, Variables: variables}
	if len(actions) != 1 || !reflect.DeepEqual(actions[0].Request, want) {
		t.Fatalf("actions = %#v, want request %#v", actions, want)
	}
}

func TestPackerBuildRequiresConventionalEntrypoint(t *testing.T) {
	client := packerdry.New(toolpacker.Artifact{})
	_, err := NewPackerWithClient(client).Build(t.Context(), t.TempDir(), nil)
	if err == nil || !strings.Contains(err.Error(), Entrypoint) {
		t.Fatalf("error = %v", err)
	}
	if len(client.Actions()) != 0 {
		t.Fatalf("Packer called despite invalid entrypoint: %#v", client.Actions())
	}
}

func TestPackerMapsMissingToolDiagnostic(t *testing.T) {
	client := packerdry.New(toolpacker.Artifact{})
	client.AddFault(packerdry.Fault{Err: toolpacker.ErrNotInstalled})
	_, err := NewPackerWithClient(client).Build(t.Context(), buildDirectory(t), nil)
	const want = "image builder is not installed\n  required executable: packer\n  hint: install Packer and retry"
	if err == nil || err.Error() != want || !errors.Is(err, toolpacker.ErrNotInstalled) {
		t.Fatalf("error = %v, want %q", err, want)
	}
}

func TestPackerBuildDecodesProbeMetadata(t *testing.T) {
	artifact := toolpacker.Artifact{
		Source: "/build/packer-manifest.json", DiskPath: "/output/disk.qcow2",
		Format: "qcow2", Architecture: "x86_64", CPUs: 2, MemoryMiB: 2048,
		HasProbes: true, ProbeRegistration: `{"version":1,"readiness":{"provider":"http","port":8080}}`,
	}
	image, err := NewPackerWithClient(packerdry.New(artifact)).Build(t.Context(), buildDirectory(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if image.Probes == nil || image.Probes.Readiness.Provider != "http" {
		t.Fatalf("image = %#v", image)
	}
}

func TestPackerBuildRejectsMalformedProbeMetadataAtomically(t *testing.T) {
	artifact := toolpacker.Artifact{Source: "/build/packer-manifest.json", DiskPath: "/output/disk.qcow2", HasProbes: true, ProbeRegistration: "{bad"}
	image, err := NewPackerWithClient(packerdry.New(artifact)).Build(t.Context(), buildDirectory(t), nil)
	if err == nil || !strings.Contains(err.Error(), "vm.probes") || image.DiskPath != "" {
		t.Fatalf("image/error = %#v, %v", image, err)
	}
}
