// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"context"
	"errors"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
)

type recordingNetwork struct{ released []domain.NetworkAttachment }

func (n *recordingNetwork) Prepare(context.Context, domain.Machine) (domain.NetworkAttachment, error) {
	return domain.NetworkAttachment{}, nil
}

func TestReconcileReturnsRuntimeObservationFailure(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{ID: "machine", Name: "node", State: domain.MachineRunning, Runtime: &domain.Runtime{PIDFile: "/runtime/qemu.pid"}}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("process inspection failed")
	reconciler := Reconciler{Store: store, Network: &recordingNetwork{}, Alive: func(domain.Machine) (bool, error) {
		return false, cause
	}}
	if err := reconciler.Reconcile(t.Context()); !errors.Is(err, cause) {
		t.Fatalf("Reconcile() error = %v, want %v", err, cause)
	}
	current, err := store.Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.State != domain.MachineRunning || current.Runtime == nil {
		t.Fatalf("machine changed after inspection failure: %#v", current)
	}
}
func (n *recordingNetwork) Release(_ context.Context, attachment domain.NetworkAttachment) error {
	n.released = append(n.released, attachment)
	return nil
}
func (n *recordingNetwork) Destroy(context.Context, domain.Network) error { return nil }

func TestReconcileStopsStaleMachinesAndCleansRuntime(t *testing.T) {
	store := state.MustNew(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "alive", Name: "alive", State: domain.MachineRunning, Runtime: &domain.Runtime{PIDFile: "/alive.pid", NICs: []domain.RuntimeNIC{{Tap: "vmtalive"}}}},
		{ID: "dead", Name: "dead", State: domain.MachineRunning, Runtime: &domain.Runtime{PIDFile: "/dead.pid", NICs: []domain.RuntimeNIC{{Tap: "vmtdead"}}}},
	} {
		if err := store.Add(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
	}
	network := &recordingNetwork{}
	reconciler := Reconciler{
		Store: store, Network: network,
		Alive: func(machine domain.Machine) (bool, error) { return machine.ID == "alive", nil },
	}
	if err := reconciler.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(network.released) != 1 || len(network.released[0].NICs) != 1 || network.released[0].NICs[0].Tap != "vmtdead" {
		t.Fatalf("released = %#v", network.released)
	}
	dead, err := store.Resolve(t.Context(), "dead")
	if err != nil || dead.State != domain.MachineStopped || dead.Runtime != nil {
		t.Fatalf("dead = %#v, %v", dead, err)
	}
	alive, err := store.Resolve(t.Context(), "alive")
	if err != nil || alive.State != domain.MachineRunning || alive.Runtime == nil {
		t.Fatalf("alive = %#v, %v", alive, err)
	}
}
