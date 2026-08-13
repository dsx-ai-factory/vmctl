package build

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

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
