// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"errors"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
)

func TestUpdateStackResourcesChangesStoppedOwnedMachine(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: "machine-id", Name: "node", Stack: "demo", State: domain.MachineStopped,
		CPUs: 2, MemoryMiB: 2048,
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, nil, nil)
	updated, err := service.UpdateStackResources(t.Context(), machine.ID, "demo",
		StackMachineResources{CPUs: 2, MemoryMiB: 2048},
		StackMachineResources{CPUs: 8, MemoryMiB: 16384},
	)
	if err != nil {
		t.Fatal(err)
	}
	if updated.CPUs != 8 || updated.MemoryMiB != 16384 || updated.ID != machine.ID || updated.Stack != "demo" {
		t.Fatalf("updated machine = %#v", updated)
	}
	persisted, err := store.Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.CPUs != 8 || persisted.MemoryMiB != 16384 {
		t.Fatalf("persisted resources = %d CPUs, %d MiB", persisted.CPUs, persisted.MemoryMiB)
	}
}

func TestUpdateStackResourcesRequiresStoppedGuest(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: "machine-id", Name: "node", Stack: "demo", State: domain.MachineRunning,
		CPUs: 2, MemoryMiB: 2048, Runtime: &domain.Runtime{QMPPath: "/qmp"},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, nil, nil)
	_, err := service.UpdateStackResources(t.Context(), machine.ID, "demo",
		StackMachineResources{CPUs: 2, MemoryMiB: 2048},
		StackMachineResources{CPUs: 4, MemoryMiB: 4096},
	)
	want := "stack machine resources can only be changed while the guest is stopped\n" +
		"  machine: node\n" +
		"  current state: running\n" +
		"  hint: retry 'vm stack up' so it can reconcile the complete resource change"
	if err == nil || err.Error() != want {
		t.Fatalf("UpdateStackResources() error = %q, want %q", err, want)
	}
}

func TestUpdateStackResourcesRejectsStaleExpectedValues(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: "machine-id", Name: "node", Stack: "demo", State: domain.MachineStopped,
		CPUs: 4, MemoryMiB: 4096,
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, nil, nil)
	_, err := service.UpdateStackResources(t.Context(), machine.ID, "demo",
		StackMachineResources{CPUs: 2, MemoryMiB: 2048},
		StackMachineResources{CPUs: 8, MemoryMiB: 16384},
	)
	if !errors.Is(err, ErrMachineResourcesChanged) {
		t.Fatalf("UpdateStackResources() error = %v, want ErrMachineResourcesChanged", err)
	}
	want := "stack machine resources changed during reconciliation\n" +
		"  machine: node\n" +
		"  expected stack: demo\n" +
		"  saved stack: demo\n" +
		"  expected CPUs: 2\n" +
		"  saved CPUs: 4\n" +
		"  expected memory: 2048 MiB\n" +
		"  saved memory: 4096 MiB\n" +
		"  change: saved machine type, CPU, or memory configuration changed\n" +
		"  hint: inspect the stack and retry 'vm stack up'"
	if err.Error() != want {
		t.Fatalf("UpdateStackResources() error = %q, want %q", err, want)
	}
	persisted, resolveErr := store.Resolve(t.Context(), machine.ID)
	if resolveErr != nil {
		t.Fatal(resolveErr)
	}
	if persisted.CPUs != 4 || persisted.MemoryMiB != 4096 {
		t.Fatalf("stale update changed resources to %d CPUs, %d MiB", persisted.CPUs, persisted.MemoryMiB)
	}
}

func TestUpdateStackResourcesPersistsMachineType(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: "machine-id", Name: "node", Stack: "demo", State: domain.MachineStopped,
		CPUs: 2, MemoryMiB: 2048,
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, nil, nil)
	updated, err := service.UpdateStackResources(t.Context(), machine.ID, "demo",
		StackMachineResources{CPUs: 2, MemoryMiB: 2048},
		StackMachineResources{MachineType: "virt,virtualization=on", CPUs: 8, MemoryMiB: 16384},
	)
	if err != nil {
		t.Fatal(err)
	}
	if updated.CPUs != 8 || updated.MemoryMiB != 16384 || updated.ID != machine.ID || updated.Stack != "demo" {
		t.Fatalf("updated machine = %#v", updated)
	}
	persisted, err := store.Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if persisted.MachineType != "virt,virtualization=on" || persisted.CPUs != 8 || persisted.MemoryMiB != 16384 {
		t.Fatalf("persisted resources = %d CPUs, %d MiB", persisted.CPUs, persisted.MemoryMiB)
	}
}

func TestUpdateStackResourcesTogglesHugeTLB(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{ID: "node", Name: "node", Stack: "demo", State: domain.MachineStopped, CPUs: 2, MemoryMiB: 2048, DiskPath: "/existing/disk.qcow2"}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, nil, nil)
	expected := StackMachineResources{CPUs: 2, MemoryMiB: 2048}
	for _, enabled := range []bool{true, false} {
		desired := expected
		desired.HugetlbBacked = enabled
		if _, err := service.UpdateStackResources(t.Context(), machine.ID, "demo", expected, desired); err != nil {
			t.Fatal(err)
		}
		got, err := store.Resolve(t.Context(), machine.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.HugetlbBacked != enabled || got.ID != machine.ID || got.DiskPath != machine.DiskPath {
			t.Fatalf("unexpected machine: %+v", got)
		}
		expected = desired
	}
}
