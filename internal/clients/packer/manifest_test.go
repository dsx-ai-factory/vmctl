package packer

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

func writeManifest(t *testing.T, directory, data string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(directory, ManifestName), []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestReadManifestUsesLastRunAndCustomMetadata(t *testing.T) {
	directory := t.TempDir()
	writeManifest(t, directory, `{
  "last_run_uuid": "new",
  "builds": [
    {"packer_run_uuid":"old", "artifact_id":"old.qcow2"},
    {"packer_run_uuid":"new", "artifact_id":"ignored", "custom_data": {
      "vm.disk_path":"output/workload.qcow2", "vm.arch":"aarch64",
      "vm.format":"raw", "vm.cpus":"1", "vm.memory_mib":"1024",
      "vm.boot_once":"network", "vm.ssh_user":"ubuntu",
      "vm.probes":"{\"version\":1}"
    }}
  ]
}`)
	artifact, err := ReadManifest(directory)
	if err != nil {
		t.Fatal(err)
	}
	if artifact.Source != filepath.Join(directory, ManifestName) ||
		artifact.DiskPath != filepath.Join(directory, "output/workload.qcow2") ||
		artifact.Architecture != "aarch64" || artifact.Format != "raw" ||
		artifact.CPUs != 1 || artifact.MemoryMiB != 1024 || !artifact.BootOnceNetwork ||
		artifact.SSHUser != "ubuntu" || !artifact.HasProbes || artifact.ProbeRegistration != `{"version":1}` {
		t.Fatalf("artifact = %#v", artifact)
	}
}

func TestReadManifestSelectsDiskFileAndDefaults(t *testing.T) {
	directory := t.TempDir()
	writeManifest(t, directory, `{"builds":[{"artifact_id":"ignored","files":[{"name":"notes.txt"},{"name":"output/disk.QCOW2"}]}]}`)
	artifact, err := ReadManifest(directory)
	if err != nil {
		t.Fatal(err)
	}
	if artifact.DiskPath != filepath.Join(directory, "output/disk.QCOW2") || artifact.Format != "qcow2" || artifact.Architecture != "x86_64" || artifact.CPUs != 2 || artifact.MemoryMiB != 2048 {
		t.Fatalf("artifact = %#v", artifact)
	}
}

func TestReadManifestClassifiesFailures(t *testing.T) {
	tests := []struct {
		name    string
		data    *string
		problem ManifestProblem
		field   string
	}{
		{name: "missing", problem: ManifestNotFound},
		{name: "malformed", data: pointer("{"), problem: ManifestMalformedJSON},
		{name: "no build", data: pointer(`{"builds":[]}`), problem: ManifestNoBuild},
		{name: "no disk", data: pointer(`{"builds":[{}]}`), problem: ManifestNoDisk},
		{name: "invalid CPUs", data: pointer(`{"builds":[{"artifact_id":"disk.qcow2","custom_data":{"vm.cpus":"zero"}}]}`), problem: ManifestInvalidField, field: "vm.cpus"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			directory := t.TempDir()
			if test.data != nil {
				writeManifest(t, directory, *test.data)
			}
			_, err := ReadManifest(directory)
			var manifest *ManifestError
			if !errors.As(err, &manifest) || manifest.Problem != test.problem || manifest.Field != test.field {
				t.Fatalf("error = %v, manifest = %#v", err, manifest)
			}
		})
	}
}

func pointer(value string) *string { return &value }
