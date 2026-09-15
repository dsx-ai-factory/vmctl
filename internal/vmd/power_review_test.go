// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"context"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

func reviewPowerBroker(t *testing.T) (*PowerBroker, *state.Store, resolvedPowerBinding) {
	t.Helper()
	directory := t.TempDir()
	store := state.MustNew(directory)
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	bmc := domain.Machine{ID: "bmc-id", Name: "bmc", VsockCID: 88, State: domain.MachineRunning}
	target := domain.Machine{ID: "target-id", Name: "target", State: domain.MachineRunning,
		Runtime: &domain.Runtime{Generation: "original", Phase: domain.RuntimeRunning}}
	for _, machine := range []domain.Machine{bmc, target} {
		if err := store.Add(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.ConfigurePowerBinding(t.Context(), bmc.ID, target.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	broker := &PowerBroker{Registry: fixedStateRegistry{directories: []string{directory}},
		Executor:         &recordingPowerExecutor{machines: map[string]domain.Machine{bmc.ID: bmc, target.ID: target}},
		RequestReconcile: func(string, vmdconfig.VMDConfig, string) {},
		NewID:            func() (string, error) { return "operation-id", nil },
	}
	t.Cleanup(broker.StopWorkers)
	resolved, err := broker.resolveBinding(t.Context(), bmc.VsockCID)
	if err != nil {
		t.Fatal(err)
	}
	return broker, store, resolved
}

func TestPowerRestartReservesBootSelectionBeforeAcknowledgement(t *testing.T) {
	broker, store, resolved := reviewPowerBroker(t)
	// Delay worker dispatch deterministically past both acknowledgement and the
	// caller restoring its persistent selection, as a Redfish BMC does.
	broker.workers = map[string]context.CancelCauseFunc{"operation-id": func(error) {}}
	if _, err := broker.SetBootDevice(t.Context(), 88, "network"); err != nil {
		t.Fatal(err)
	}
	if _, err := broker.Apply(t.Context(), 88, "ForceRestart"); err != nil {
		t.Fatal(err)
	}
	if _, err := broker.SetBootDevice(t.Context(), 88, "disk"); err != nil {
		t.Fatal(err)
	}
	machine, err := store.Resolve(t.Context(), resolved.Binding.TargetMachineID)
	if err != nil {
		t.Fatal(err)
	}
	if machine.Restart == nil || !machine.Restart.BootOnceNetwork || machine.PendingBootOnceNetwork {
		t.Fatalf("acknowledged restart lost its reserved network selection: %#v", machine)
	}
}
