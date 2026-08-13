package build

import (
	"os"
	"path/filepath"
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

func TestPackerEnvironmentIsDeterministic(t *testing.T) {
	got := packerEnvironment(map[string]string{"z": "last", "a": "first"})
	if len(got) != 2 || got[0] != "PACKER_VAR_a=first" || got[1] != "PACKER_VAR_z=last" {
		t.Fatalf("environment = %#v", got)
	}
}
