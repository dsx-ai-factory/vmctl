// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"context"
	"errors"
	"strings"
	"testing"

	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
)

type recordingNetwork struct{ released []domain.NetworkAttachment }

type identityObserver struct {
	identity      domain.ProcessIdentity
	alive         bool
	err           error
	launchPresent bool
	launchErr     error
}

func (o identityObserver) Alive(context.Context, domain.Machine) (bool, error) {
	return o.alive, o.err
}

func (o identityObserver) RuntimeIdentity(context.Context, domain.Machine) (domain.ProcessIdentity, bool, error) {
	return o.identity, o.alive, o.err
}

func (o identityObserver) RuntimeLaunchPresent(context.Context, domain.Machine) (bool, error) {
	return o.launchPresent, o.launchErr
}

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

func TestReconcileTreatsRecycledRuntimePIDAsStale(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: "machine", Name: "node", State: domain.MachineRunning,
		Runtime: &domain.Runtime{
			PIDFile: "/runtime/qemu.pid", PID: 4242, ProcessStartTime: 91, HostBootID: "host-boot",
			NICs: []domain.RuntimeNIC{{Tap: "vmtnode"}},
		},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	network := &recordingNetwork{}
	reconciler := New(store, network, identityObserver{err: &toolqemu.ProcessIdentityError{
		SavedPID: machine.Runtime.PID, SavedStartTime: machine.Runtime.ProcessStartTime, SavedHostBootID: machine.Runtime.HostBootID,
		ObservedPID: machine.Runtime.PID, ObservedStartTime: machine.Runtime.ProcessStartTime + 1, ObservedHostBootID: machine.Runtime.HostBootID,
	}})
	if err := reconciler.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(network.released) != 1 || len(network.released[0].NICs) != 1 || network.released[0].NICs[0].Tap != "vmtnode" {
		t.Fatalf("released = %#v", network.released)
	}
	current, err := store.Resolve(t.Context(), machine.ID)
	if err != nil || current.State != domain.MachineStopped || current.Runtime != nil {
		t.Fatalf("reconciled machine = %#v, %v", current, err)
	}
}

func TestReconcileBackfillsIdentityForLiveLegacyRuntime(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{ID: "machine", Name: "node", State: domain.MachineRunning, Runtime: &domain.Runtime{PIDFile: "/runtime/qemu.pid"}}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	identity := domain.ProcessIdentity{PID: 4242, StartTime: 91, HostBootID: "host-boot"}
	reconciler := New(store, &recordingNetwork{}, identityObserver{identity: identity, alive: true})
	if err := reconciler.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	current, err := store.Resolve(t.Context(), machine.ID)
	if err != nil || current.Runtime == nil || current.Runtime.PID != identity.PID || current.Runtime.ProcessStartTime != identity.StartTime || current.Runtime.HostBootID != identity.HostBootID {
		t.Fatalf("reconciled runtime = %#v, %v", current.Runtime, err)
	}
}

func TestReconcileRejectsIncompleteLiveProcessIdentity(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{ID: "machine", Name: "node", State: domain.MachineRunning, Runtime: &domain.Runtime{PIDFile: "/runtime/qemu.pid"}}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	reconciler := New(store, &recordingNetwork{}, identityObserver{
		identity: domain.ProcessIdentity{PID: 4242}, alive: true,
	})
	err := reconciler.Reconcile(t.Context())
	if err == nil || !strings.Contains(err.Error(), "process identity is incomplete") {
		t.Fatalf("Reconcile() error = %v, want incomplete identity failure", err)
	}
	current, resolveErr := store.Resolve(t.Context(), machine.ID)
	if resolveErr != nil || current.Runtime == nil || current.Runtime.PID != 0 {
		t.Fatalf("machine changed after incomplete identity: %#v, %v", current, resolveErr)
	}
}

func TestReconcileReportsUnavailablePendingRuntimeCleaner(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: "machine", Name: "node", State: domain.MachineStopped,
		Runtime: &domain.Runtime{PIDFile: "/runtime/qemu.pid", QMPPath: "/runtime/qmp.sock"},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	identity := domain.ProcessIdentity{PID: 4242, StartTime: 91, HostBootID: "host-boot"}
	err := New(store, &recordingNetwork{}, identityObserver{identity: identity, alive: true}).Reconcile(t.Context())
	want := "pending machine runtime cannot be cleaned during reconciliation\n" +
		"  machine: node\n" +
		"  hint: retry with the QEMU runtime cleanup provider available"
	if err == nil || err.Error() != want {
		t.Fatalf("Reconcile() error = %q, want %q", err, want)
	}
	current, resolveErr := store.Resolve(t.Context(), machine.ID)
	if resolveErr != nil || current.State != domain.MachineStopped || current.Runtime == nil || current.Runtime.PID != identity.PID {
		t.Fatalf("pending machine after unavailable cleanup = %#v, %v", current, resolveErr)
	}
}

func TestReconcilePreservesUnresolvedPendingRuntimeWhileLaunchIsPresent(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: "machine", Name: "node", State: domain.MachineStopped,
		Runtime: &domain.Runtime{PIDFile: "/runtime/qemu.pid", QMPPath: "/runtime/qmp.sock"},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	network := &recordingNetwork{}
	if err := New(store, network, identityObserver{launchPresent: true}).Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	current, err := store.Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if current.State != domain.MachineStopped || current.Runtime == nil || len(network.released) != 0 {
		t.Fatalf("unresolved pending machine/network = %#v/%#v, want retained runtime and networking", current, network.released)
	}
}

func TestReconcilePreservesUnresolvedPendingRuntimeAfterLaunchInspectionFailure(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: "machine", Name: "node", State: domain.MachineStopped,
		Runtime: &domain.Runtime{PIDFile: "/runtime/qemu.pid", QMPPath: "/runtime/qmp.sock"},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("process inventory unavailable")
	network := &recordingNetwork{}
	err := New(store, network, identityObserver{launchErr: cause}).Reconcile(t.Context())
	want := "pending machine runtime launch could not be inspected during reconciliation\n" +
		"  machine: node\n" +
		"  system error: process inventory unavailable"
	if err == nil || err.Error() != want || !errors.Is(err, cause) {
		t.Fatalf("Reconcile() error = %q, want %q", err, want)
	}
	current, resolveErr := store.Resolve(t.Context(), machine.ID)
	if resolveErr != nil || current.Runtime == nil || len(network.released) != 0 {
		t.Fatalf("unresolved pending machine/network after inspection failure = %#v/%#v, %v", current, network.released, resolveErr)
	}
}
