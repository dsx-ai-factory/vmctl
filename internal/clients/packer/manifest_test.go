// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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
      "vm.format":"raw", "vm.cpu_model":"max", "vm.cpus":"1", "vm.memory_mib":"1024",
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
		artifact.Architecture != "aarch64" || artifact.Format != "raw" || artifact.CPUModel != "max" ||
		artifact.CPUs != 1 || artifact.MemoryMiB != 1024 || !artifact.BootOnceNetwork ||
		artifact.SSHUser != "ubuntu" || !artifact.HasProbes || artifact.ProbeRegistration != `{"version":1}` {
		t.Fatalf("artifact = %#v", artifact)
	}
}

func TestReadManifestUsesRuntimeDefaults(t *testing.T) {
	directory := t.TempDir()
	writeManifest(t, directory, `{"last_run_uuid":"run","builds":[{"packer_run_uuid":"run","custom_data":{"vm.disk_path":"output/disk.qcow2"}}]}`)
	artifact, err := ReadManifest(directory)
	if err != nil {
		t.Fatal(err)
	}
	if artifact.DiskPath != filepath.Join(directory, "output/disk.qcow2") || artifact.Format != "qcow2" || artifact.Architecture != "x86_64" || artifact.CPUModel != "" || artifact.CPUs != 2 || artifact.MemoryMiB != 2048 {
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
		{name: "no build", data: pointer(`{"last_run_uuid":"run","builds":[]}`), problem: ManifestNoBuild},
		{name: "unmatched build", data: pointer(`{"last_run_uuid":"run","builds":[{"packer_run_uuid":"old","custom_data":{"vm.disk_path":"old.qcow2"}}]}`), problem: ManifestNoBuild},
		{name: "no disk", data: pointer(`{"last_run_uuid":"run","builds":[{"packer_run_uuid":"run","artifact_id":"disk.qcow2","files":[{"name":"disk.qcow2"}]}]}`), problem: ManifestNoDisk},
		{name: "invalid CPUs", data: pointer(`{"last_run_uuid":"run","builds":[{"packer_run_uuid":"run","custom_data":{"vm.disk_path":"disk.qcow2","vm.cpus":"zero"}}]}`), problem: ManifestInvalidField, field: "vm.cpus"},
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
