// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/backend"
	qemubackend "github.com/nvidia-dev/vmctl/internal/backend/qemu"
	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/lifecycle"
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

type runtimeReplacementClient struct {
	toolqemu.Client
	entered             chan struct{}
	replacementFinished chan struct{}
	identity            domain.ProcessIdentity
	targets             chan toolqemu.Target
}

func (c *runtimeReplacementClient) ObserveProcess(ctx context.Context, target toolqemu.Target) (toolqemu.ProcessObservation, error) {
	if c.targets != nil {
		select {
		case c.targets <- target:
		case <-ctx.Done():
			return toolqemu.ProcessObservation{}, ctx.Err()
		}
	}
	close(c.entered)
	select {
	case <-c.replacementFinished:
		return toolqemu.ProcessObservation{
			Alive: true, PID: c.identity.PID, StartTime: c.identity.StartTime, HostBootID: c.identity.HostBootID,
		}, nil
	case <-ctx.Done():
		return toolqemu.ProcessObservation{}, ctx.Err()
	}
}

type forcedRestartBackend struct {
	killEntered chan struct{}
	releaseKill chan struct{}
	replacement *domain.Runtime
}

func (b *forcedRestartBackend) Start(context.Context, domain.Machine, domain.NetworkAttachment, backend.StartOptions) (*domain.Runtime, error) {
	replacement := *b.replacement
	replacement.NICs = append([]domain.RuntimeNIC(nil), b.replacement.NICs...)
	return &replacement, nil
}

func (*forcedRestartBackend) Stop(context.Context, domain.Machine) error { return nil }

func (b *forcedRestartBackend) Kill(ctx context.Context, _ domain.Machine) error {
	close(b.killEntered)
	select {
	case <-b.releaseKill:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (*forcedRestartBackend) Freeze(context.Context, domain.Machine) error   { return nil }
func (*forcedRestartBackend) Unfreeze(context.Context, domain.Machine) error { return nil }

type restartNetwork struct {
	attachment domain.NetworkAttachment
}

func (n restartNetwork) Prepare(context.Context, domain.Machine) (domain.NetworkAttachment, error) {
	return n.attachment, nil
}

func (restartNetwork) Release(context.Context, domain.NetworkAttachment) error { return nil }
func (restartNetwork) Destroy(context.Context, domain.Network) error           { return nil }

type blockingReleaseNetwork struct {
	entered    chan struct{}
	release    chan struct{}
	attachment domain.NetworkAttachment
}

func (*blockingReleaseNetwork) Prepare(context.Context, domain.Machine) (domain.NetworkAttachment, error) {
	return domain.NetworkAttachment{}, nil
}

func (n *blockingReleaseNetwork) Release(ctx context.Context, attachment domain.NetworkAttachment) error {
	n.attachment = attachment
	close(n.entered)
	select {
	case <-n.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (*blockingReleaseNetwork) Destroy(context.Context, domain.Network) error { return nil }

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

func TestReconcilePreventsRuntimeGenerationReplacementDuringObservation(t *testing.T) {
	directory := t.TempDir()
	firstStore := state.MustNew(directory)
	secondStore := state.MustNew(directory)
	t.Cleanup(func() {
		if err := errors.Join(secondStore.Close(), firstStore.Close()); err != nil {
			t.Error(err)
		}
	})

	firstIdentity := domain.ProcessIdentity{PID: 41, StartTime: 51, HostBootID: "first-host-boot"}
	secondIdentity := domain.ProcessIdentity{PID: 42, StartTime: 52, HostBootID: "second-host-boot"}
	machine := domain.Machine{
		ID: "aa000000-0000-4000-8000-000000000001", Name: "node",
		State: domain.MachineRunning,
		Runtime: &domain.Runtime{
			PIDFile: "/runtime/qemu.pid", QMPPath: "/runtime/qmp.sock",
			PID: firstIdentity.PID, ProcessStartTime: firstIdentity.StartTime, HostBootID: firstIdentity.HostBootID,
		},
	}
	if err := firstStore.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	client := &runtimeReplacementClient{
		entered: make(chan struct{}), replacementFinished: make(chan struct{}), identity: firstIdentity,
	}
	reconcileResult := make(chan error, 1)
	go func() {
		reconciler := New(firstStore, nil, qemubackend.NewWithClient(client))
		reconcileResult <- reconciler.Reconcile(t.Context())
	}()
	select {
	case <-client.entered:
	case <-time.After(time.Second):
		t.Fatal("reconciliation did not begin runtime observation")
	}

	claimResult := make(chan error, 1)
	go func() {
		claimCtx, cancelClaim := context.WithTimeout(t.Context(), 75*time.Millisecond)
		releaseClaim, claimErr := secondStore.ClaimMachineOperation(claimCtx, machine.ID)
		cancelClaim()
		if claimErr != nil {
			close(client.replacementFinished)
			claimResult <- claimErr
			return
		}
		_, updateErr := secondStore.Update(t.Context(), machine.ID, func(current *domain.Machine) error {
			current.Runtime.PID = secondIdentity.PID
			current.Runtime.ProcessStartTime = secondIdentity.StartTime
			current.Runtime.HostBootID = secondIdentity.HostBootID
			return nil
		})
		client.identity = secondIdentity
		releaseErr := releaseClaim()
		close(client.replacementFinished)
		claimResult <- errors.Join(updateErr, releaseErr)
	}()

	claimErr := <-claimResult
	if err := <-reconcileResult; err != nil {
		t.Fatalf("Reconcile() error = %v; an unclaimed pass would compare the first saved identity with the replacement runtime", err)
	}
	if !errors.Is(claimErr, context.DeadlineExceeded) {
		t.Fatalf("runtime replacement claim error = %v, want reconciliation to hold the machine claim", claimErr)
	}
}

func TestReconcileWaitsForForcedRestartAndReloadsRuntimeGeneration(t *testing.T) {
	directory := t.TempDir()
	lifecycleStore := state.MustNew(directory)
	reconcileStore := state.MustNew(directory)
	t.Cleanup(func() {
		if err := errors.Join(reconcileStore.Close(), lifecycleStore.Close()); err != nil {
			t.Error(err)
		}
	})

	firstIdentity := domain.ProcessIdentity{PID: 41, StartTime: 51, HostBootID: "first-host-boot"}
	secondIdentity := domain.ProcessIdentity{PID: 42, StartTime: 52, HostBootID: "second-host-boot"}
	const pidFile = "/runtime/qemu.pid"
	const tap = "vmttest"
	machine := domain.Machine{
		ID: "aa000000-0000-4000-8000-000000000002", Name: "node", State: domain.MachineRunning,
		Runtime: &domain.Runtime{
			PIDFile: pidFile, QMPPath: "/runtime/qmp.sock",
			PID: firstIdentity.PID, ProcessStartTime: firstIdentity.StartTime, HostBootID: firstIdentity.HostBootID,
			NICs: []domain.RuntimeNIC{{Tap: tap}},
		},
	}
	if err := lifecycleStore.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}

	releaseKill := make(chan struct{})
	defer func() {
		select {
		case <-releaseKill:
		default:
			close(releaseKill)
		}
	}()
	runtime := &forcedRestartBackend{
		killEntered: make(chan struct{}), releaseKill: releaseKill,
		replacement: &domain.Runtime{
			PIDFile: pidFile, QMPPath: "/runtime/qmp.sock",
			PID: secondIdentity.PID, ProcessStartTime: secondIdentity.StartTime, HostBootID: secondIdentity.HostBootID,
			NICs: []domain.RuntimeNIC{{Tap: tap}},
		},
	}
	service := lifecycle.NewMachineService(lifecycleStore, nil, runtime, restartNetwork{
		attachment: domain.NetworkAttachment{NICs: []domain.NICAttachment{{Tap: tap}}},
	})
	type restartOutcome struct {
		machine domain.Machine
		err     error
	}
	restartResult := make(chan restartOutcome, 1)
	go func() {
		restarted, err := service.Restart(t.Context(), machine.ID, true)
		restartResult <- restartOutcome{machine: restarted, err: err}
	}()
	select {
	case <-runtime.killEntered:
	case <-time.After(time.Second):
		t.Fatal("forced restart did not reach runtime replacement")
	}

	replacementFinished := make(chan struct{})
	defer func() {
		select {
		case <-replacementFinished:
		default:
			close(replacementFinished)
		}
	}()
	client := &runtimeReplacementClient{
		entered: make(chan struct{}), replacementFinished: replacementFinished,
		identity: secondIdentity, targets: make(chan toolqemu.Target, 1),
	}
	reconcileNetwork := &recordingNetwork{}
	reconcileResult := make(chan error, 1)
	go func() {
		reconciler := New(reconcileStore, reconcileNetwork, qemubackend.NewWithClient(client))
		reconcileResult <- reconciler.Reconcile(t.Context())
	}()

	observedWhileRestartHeldClaim := false
	var earlyReconcileErr error
	reconcileReturnedEarly := false
	select {
	case <-client.entered:
		observedWhileRestartHeldClaim = true
	case earlyReconcileErr = <-reconcileResult:
		reconcileReturnedEarly = true
	case <-time.After(100 * time.Millisecond):
	}
	close(releaseKill)

	var restart restartOutcome
	select {
	case restart = <-restartResult:
	case <-time.After(time.Second):
		t.Fatal("forced restart did not complete")
	}
	close(replacementFinished)

	reconcileErr := earlyReconcileErr
	if !reconcileReturnedEarly {
		select {
		case reconcileErr = <-reconcileResult:
		case <-time.After(time.Second):
			t.Fatal("reconciliation did not complete after forced restart")
		}
	}
	if restart.err != nil || restart.machine.Runtime == nil || restart.machine.Runtime.PID != secondIdentity.PID {
		t.Fatalf("Restart() = %#v, %v, want replacement runtime", restart.machine, restart.err)
	}
	if observedWhileRestartHeldClaim {
		t.Error("reconciliation observed the saved runtime while forced restart held the machine claim")
	}
	if reconcileReturnedEarly {
		t.Errorf("reconciliation returned before forced restart completed: %v", earlyReconcileErr)
	}
	if reconcileErr != nil {
		t.Fatalf("Reconcile() error = %v, want replacement generation accepted", reconcileErr)
	}

	var target toolqemu.Target
	select {
	case target = <-client.targets:
	case <-time.After(time.Second):
		t.Fatal("replacement runtime was not observed")
	}
	if target.Runtime.PIDFile != pidFile || target.Runtime.PID != secondIdentity.PID ||
		target.Runtime.ProcessStartTime != secondIdentity.StartTime || target.Runtime.HostBootID != secondIdentity.HostBootID {
		t.Fatalf("observed runtime = %#v, want reloaded replacement identity", target.Runtime)
	}
	if len(reconcileNetwork.released) != 0 {
		t.Fatalf("reconciliation released replacement networking: %#v", reconcileNetwork.released)
	}
	saved, err := reconcileStore.Resolve(t.Context(), machine.ID)
	if err != nil || saved.State != domain.MachineRunning || saved.Runtime == nil || saved.Runtime.PID != secondIdentity.PID {
		t.Fatalf("saved replacement runtime = %#v, %v", saved, err)
	}
}

func TestReconcileHoldsMachineClaimThroughStaleRuntimeCleanup(t *testing.T) {
	directory := t.TempDir()
	reconcileStore := state.MustNew(directory)
	competingStore := state.MustNew(directory)
	t.Cleanup(func() {
		if err := errors.Join(competingStore.Close(), reconcileStore.Close()); err != nil {
			t.Error(err)
		}
	})
	machine := domain.Machine{
		ID: "aa000000-0000-4000-8000-000000000003", Name: "node", State: domain.MachineRunning,
		Runtime: &domain.Runtime{
			PIDFile: "/runtime/qemu.pid", PID: 41, ProcessStartTime: 51, HostBootID: "host-boot",
			NICs: []domain.RuntimeNIC{{Tap: "vmttest"}},
		},
	}
	if err := reconcileStore.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	network := &blockingReleaseNetwork{entered: make(chan struct{}), release: make(chan struct{})}
	defer func() {
		select {
		case <-network.release:
		default:
			close(network.release)
		}
	}()
	reconcileResult := make(chan error, 1)
	go func() {
		reconciler := Reconciler{Store: reconcileStore, Network: network, Alive: func(domain.Machine) (bool, error) {
			return false, nil
		}}
		reconcileResult <- reconciler.Reconcile(t.Context())
	}()
	select {
	case <-network.entered:
	case <-time.After(time.Second):
		t.Fatal("stale runtime cleanup did not reach network release")
	}

	claimCtx, cancelClaim := context.WithTimeout(t.Context(), 75*time.Millisecond)
	releaseClaim, claimErr := competingStore.ClaimMachineOperation(claimCtx, machine.ID)
	cancelClaim()
	if releaseClaim != nil {
		if err := releaseClaim(); err != nil {
			t.Error(err)
		}
	}
	close(network.release)
	select {
	case err := <-reconcileResult:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("stale runtime reconciliation did not complete")
	}
	if !errors.Is(claimErr, context.DeadlineExceeded) {
		t.Fatalf("competing machine claim error = %v, want cleanup to retain the reconciliation claim", claimErr)
	}
	if len(network.attachment.NICs) != 1 || network.attachment.NICs[0].Tap != "vmttest" {
		t.Fatalf("released attachment = %#v", network.attachment)
	}
	saved, err := reconcileStore.Resolve(t.Context(), machine.ID)
	if err != nil || saved.State != domain.MachineStopped || saved.Runtime != nil {
		t.Fatalf("reconciled stale runtime = %#v, %v", saved, err)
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
