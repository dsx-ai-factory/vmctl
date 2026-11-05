// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package lifecycle

import (
	"path/filepath"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
)

// TPM state lives in the machine's storage directory, so destroying the
// machine destroys its TPM identity; one CA at the state root signs every TPM.
func TestRuntimeStartOptionsLocateMachineTPM(t *testing.T) {
	dir := t.TempDir()
	service := transitionService{StateDirectory: dir}
	options, err := service.runtimeStartOptions(t.Context(), domain.Machine{ID: "node", Name: "node", TPM: true}, backend.StartOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := backend.TPMOptions{StateDirectory: filepath.Join(dir, "machines", "node", "tpm"), CertificateAuthorityDirectory: filepath.Join(dir, "tpm-ca")}
	if options.TPM == nil || *options.TPM != want {
		t.Fatalf("TPM options = %+v, want %+v", options.TPM, want)
	}
	storage, err := destructionStoragePath(dir, "node")
	if err != nil || filepath.Dir(options.TPM.StateDirectory) != storage {
		t.Fatalf("TPM state %q is outside machine storage %q: %v", options.TPM.StateDirectory, storage, err)
	}
	options, err = service.runtimeStartOptions(t.Context(), domain.Machine{ID: "node", Name: "node"}, backend.StartOptions{TPM: &want})
	if err != nil || options.TPM != nil {
		t.Fatalf("TPM options for a machine without TPM = %+v, %v", options.TPM, err)
	}
}

func TestRuntimeStartOptionsRejectUnsafeTPMIdentity(t *testing.T) {
	service := transitionService{StateDirectory: t.TempDir()}
	if _, err := service.runtimeStartOptions(t.Context(), domain.Machine{ID: "../node", Name: "node", TPM: true}, backend.StartOptions{}); err == nil {
		t.Fatal("accepted a TPM path outside machine storage")
	}
}

func TestUpdateStackResourcesTogglesTPM(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{ID: "node", Name: "node", Stack: "demo", State: domain.MachineStopped, CPUs: 2, MemoryMiB: 2048, DiskPath: "/existing/disk.qcow2"}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, nil, nil)
	expected := StackMachineResources{CPUs: 2, MemoryMiB: 2048}
	for _, enabled := range []bool{true, false} {
		desired := expected
		desired.TPM = enabled
		if _, err := service.UpdateStackResources(t.Context(), machine.ID, "demo", expected, desired); err != nil {
			t.Fatal(err)
		}
		got, err := store.Resolve(t.Context(), machine.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.TPM != enabled || got.ID != machine.ID || got.DiskPath != machine.DiskPath {
			t.Fatalf("unexpected machine: %+v", got)
		}
		expected = desired
	}
}
