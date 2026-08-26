// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build recoverytest

package reconcile

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/action"
	qemubackend "github.com/nvidia-dev/vmctl/internal/backend/qemu"
	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	qemudry "github.com/nvidia-dev/vmctl/internal/clients/qemu/dryrun"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/recoverymatrix"
	"github.com/nvidia-dev/vmctl/internal/state"
)

func TestReconcileCleansPendingRuntimeAfterWorkerCrash(t *testing.T) {
	const machineID = "pending-machine"
	runtimeDir := t.TempDir()
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: machineID, Name: "node", State: domain.MachineStopped,
		Runtime: &domain.Runtime{
			PIDFile: filepath.Join(runtimeDir, machineID, "qemu.pid"),
			QMPPath: filepath.Join(runtimeDir, machineID, "qmp.sock"),
			LogPath: filepath.Join(runtimeDir, machineID, "qemu.log"),
			NICs: []domain.RuntimeNIC{{
				AttachmentID: "network-id", NetworkID: "network-id", Tap: "vmtap0",
				NamespacePID: 41, Phase: domain.RuntimeNICPrepared,
			}},
		},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}

	client := qemudry.New(runtimeDir)
	injector := recoverymatrix.NewInjector(recoverymatrix.Injection{Occurrence: 1, Phase: recoverymatrix.After})
	_, err := client.Start(action.WithController(t.Context(), injector), toolqemu.StartRequest{
		ID: machineID, Name: machine.Name, Architecture: "x86_64", CPUs: 1, MemoryMiB: 512,
	})
	if !errors.Is(err, recoverymatrix.ErrInjected) {
		t.Fatalf("Start() error = %v, want injected post-launch failure", err)
	}
	if want := []string{"start QEMU process"}; !reflect.DeepEqual(injector.Plan(), want) {
		t.Fatalf("injected action plan = %#v, want %#v", injector.Plan(), want)
	}
	if runtime := client.Machines()[machineID]; runtime.State != toolqemu.RuntimeRunning {
		t.Fatalf("QEMU runtime after simulated worker crash = %#v, want running", runtime)
	}

	backend := qemubackend.NewWithClient(client)
	network := &recordingNetwork{}
	if err := New(store, network, backend).Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	reconciled, err := store.Resolve(t.Context(), machineID)
	if err != nil {
		t.Fatal(err)
	}
	if reconciled.State != domain.MachineStopped || reconciled.Runtime != nil {
		t.Fatalf("reconciled machine = %#v, want stopped machine without pending runtime", reconciled)
	}
	if runtime := client.Machines()[machineID]; runtime.State != toolqemu.RuntimeStopped {
		t.Fatalf("QEMU runtime after reconciliation = %#v, want stopped", runtime)
	}
	if len(network.released) != 1 || len(network.released[0].NICs) != 1 || network.released[0].NICs[0].Tap != "vmtap0" || network.released[0].NICs[0].NamespacePID != 41 {
		t.Fatalf("released pending runtime networking = %#v", network.released)
	}
}
