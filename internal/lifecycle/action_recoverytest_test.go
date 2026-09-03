// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build recoverytest

package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/backend"
	qemubackend "github.com/nvidia-dev/vmctl/internal/backend/qemu"
	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	qemudry "github.com/nvidia-dev/vmctl/internal/clients/qemu/dryrun"
	qemuimgdry "github.com/nvidia-dev/vmctl/internal/clients/qemuimg/dryrun"
	"github.com/nvidia-dev/vmctl/internal/disk"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/internal/reconcile"
	"github.com/nvidia-dev/vmctl/internal/recoverymatrix"
	"github.com/nvidia-dev/vmctl/internal/state"
)

const recoveryMachineID = "bb000000-0000-4000-8000-000000000020"

type createRecoveryFixture struct {
	store   *state.Store
	disks   *qemuimgdry.Client
	service MachineService
	request CreationRequest
}

func newCreateRecoveryFixture(t *testing.T) createRecoveryFixture {
	t.Helper()
	store := state.MustNew(t.TempDir())
	imagePath := filepath.Join(t.TempDir(), "base.qcow2")
	if err := os.WriteFile(imagePath, []byte("base image"), 0o600); err != nil {
		t.Fatal(err)
	}
	image := domain.Image{
		ID: "aa000000-0000-4000-8000-000000000020", Tag: "base", DiskPath: imagePath,
		Format: "qcow2", Arch: "x86_64", CreatedAt: time.Date(2026, 8, 22, 12, 0, 0, 0, time.UTC),
	}
	if err := store.AddImage(t.Context(), image); err != nil {
		t.Fatal(err)
	}
	image, err := store.ResolveImage(t.Context(), image.Tag)
	if err != nil {
		t.Fatal(err)
	}
	disks := qemuimgdry.New()
	return createRecoveryFixture{
		store: store, disks: disks,
		service: NewMachineService(store, disk.NewCloner(disks), nil, nil),
		request: CreationRequest{
			Machine: domain.Machine{
				ID: recoveryMachineID, Name: "node", Image: image.Tag,
				BackingImageID: image.ID, BackingImageHash: image.Hash,
				Arch: "x86_64", CPUs: 2, MemoryMiB: 1024, State: domain.MachineStopped,
			},
			Image: &image,
		},
	}
}

func TestMachineCreateRecoversAfterEveryDiscoveredAction(t *testing.T) {
	recoverymatrix.Exercise(t, recoverymatrix.Scenario[createRecoveryFixture]{
		New: newCreateRecoveryFixture,
		Run: func(ctx context.Context, fixture createRecoveryFixture) error {
			_, err := fixture.service.Create(ctx, fixture.request)
			return err
		},
		AcceptRecoveryError: func(err error) bool { return errors.Is(err, state.ErrNameExists) },
		Verify: func(t *testing.T, fixture createRecoveryFixture) {
			t.Helper()
			machine, err := fixture.store.Resolve(t.Context(), recoveryMachineID)
			if err != nil {
				t.Fatal(err)
			}
			expectedDisk := filepath.Join(fixture.store.Dir(), "machines", recoveryMachineID, "disk.qcow2")
			if machine.State != domain.MachineStopped || machine.DiskPath != expectedDisk {
				t.Fatalf("machine = %#v", machine)
			}
			if _, exists := fixture.disks.Artifacts()[expectedDisk]; !exists {
				t.Fatalf("QEMU image overlay %q is absent", expectedDisk)
			}
		},
		WantPlan: []string{"create machine storage directory", "create QEMU image overlay", "add machine state"},
	})
}

type startRecoveryFixture struct {
	store   *state.Store
	runtime *qemudry.Client
	service MachineService
}

func newStartRecoveryFixture(t *testing.T) startRecoveryFixture {
	t.Helper()
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: recoveryMachineID, Name: "node", DiskPath: "/images/node.qcow2",
		Arch: "x86_64", CPUs: 2, MemoryMiB: 1024, MaxNICSlots: 4, State: domain.MachineStopped,
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	runtime := qemudry.New(t.TempDir())
	service := NewMachineService(store, nil, qemubackend.NewWithClient(runtime), nil)
	return startRecoveryFixture{store: store, runtime: runtime, service: service}
}

func TestMachineStartRecoversAfterEveryDiscoveredAction(t *testing.T) {
	recoverymatrix.Exercise(t, recoverymatrix.Scenario[startRecoveryFixture]{
		New: newStartRecoveryFixture,
		Run: func(ctx context.Context, fixture startRecoveryFixture) error {
			_, err := fixture.service.Start(ctx, recoveryMachineID)
			return err
		},
		AcceptRecoveryError: func(err error) bool { return errors.Is(err, ErrInvalidState) },
		Verify: func(t *testing.T, fixture startRecoveryFixture) {
			t.Helper()
			machine, err := fixture.store.Resolve(t.Context(), recoveryMachineID)
			if err != nil {
				t.Fatal(err)
			}
			runtime, exists := fixture.runtime.Machines()[recoveryMachineID]
			if machine.State != domain.MachineRunning || machine.Runtime == nil || !exists || runtime.State != toolqemu.RuntimeRunning {
				t.Fatalf("saved machine = %#v; QEMU runtime = %#v, present = %t", machine, runtime, exists)
			}
		},
		WantPlan: []string{
			"update machine state", "update machine state",
			"launch machine runtime", "start QEMU process", "update machine state",
		},
	})
}

type runningCreateRecoveryFixture struct {
	createRecoveryFixture
	runtime *qemudry.Client
}

func newRunningCreateRecoveryFixture(t *testing.T) runningCreateRecoveryFixture {
	t.Helper()
	fixture := newCreateRecoveryFixture(t)
	runtime := qemudry.New(t.TempDir())
	fixture.service = NewMachineService(fixture.store, disk.NewCloner(fixture.disks), qemubackend.NewWithClient(runtime), nil)
	fixture.request.Start = true
	return runningCreateRecoveryFixture{createRecoveryFixture: fixture, runtime: runtime}
}

func TestMachineCreateCleansAmbiguousRuntimeBeforeRegistrationCleanup(t *testing.T) {
	discoveryFixture := newRunningCreateRecoveryFixture(t)
	discovery := recoverymatrix.NewRecorder()
	if _, err := discoveryFixture.service.Create(action.WithController(t.Context(), discovery), discoveryFixture.request); err != nil {
		t.Fatal(err)
	}
	startOccurrence := 0
	for _, event := range discovery.Events() {
		if event.Phase == recoverymatrix.Before && event.Description == "start QEMU process" {
			startOccurrence = event.Occurrence
			break
		}
	}
	if startOccurrence == 0 {
		t.Fatalf("start QEMU process action is absent from plan: %#v", discovery.Plan())
	}

	fixture := newRunningCreateRecoveryFixture(t)
	observationFailure := errors.New("QEMU start result could not be observed")
	fixture.runtime.AddFault(qemudry.Fault{
		Operation: toolqemu.OperationObserve, Occurrence: 1,
		Point: qemudry.BeforeEffect, Err: observationFailure,
	})
	injector := recoverymatrix.NewInjector(recoverymatrix.Injection{
		Occurrence: startOccurrence, Phase: recoverymatrix.After,
	})
	_, startErr := fixture.service.Create(action.WithController(t.Context(), injector), fixture.request)
	if !errors.Is(startErr, recoverymatrix.ErrInjected) || !errors.Is(startErr, observationFailure) {
		t.Fatalf("Create error = %v, want injected launch and observation failures", startErr)
	}

	if _, err := fixture.store.Resolve(t.Context(), recoveryMachineID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("Resolve after failed creation error = %v, want identifier.ErrNotFound", err)
	}
	if runtime := fixture.runtime.Machines()[recoveryMachineID]; runtime.State != toolqemu.RuntimeStopped {
		t.Fatalf("QEMU runtime survived failed-creation registration cleanup: %#v", runtime)
	}
}

type transitionRecoveryCase struct {
	name        string
	prepare     func(*testing.T, startRecoveryFixture)
	run         func(context.Context, MachineService) error
	wantState   domain.MachineState
	wantRuntime toolqemu.RuntimeState
	wantPlan    []string
}

func TestMachineTransitionsRecoverAfterEveryDiscoveredAction(t *testing.T) {
	cases := []transitionRecoveryCase{
		{
			name: "stop",
			prepare: func(t *testing.T, fixture startRecoveryFixture) {
				startRecoveryMachine(t, fixture)
			},
			run: func(ctx context.Context, service MachineService) error {
				_, err := service.Stop(ctx, recoveryMachineID)
				return err
			},
			wantState: domain.MachineStopped, wantRuntime: toolqemu.RuntimeStopped,
			wantPlan: []string{"update machine state", "request QEMU shutdown", "update machine state"},
		},
		{
			name: "kill",
			prepare: func(t *testing.T, fixture startRecoveryFixture) {
				startRecoveryMachine(t, fixture)
			},
			run: func(ctx context.Context, service MachineService) error {
				_, err := service.Kill(ctx, recoveryMachineID)
				return err
			},
			wantState: domain.MachineStopped, wantRuntime: toolqemu.RuntimeStopped,
			wantPlan: []string{"update machine state", "force QEMU stop", "update machine state"},
		},
		{
			name: "freeze",
			prepare: func(t *testing.T, fixture startRecoveryFixture) {
				startRecoveryMachine(t, fixture)
			},
			run: func(ctx context.Context, service MachineService) error {
				_, err := service.Freeze(ctx, recoveryMachineID)
				return err
			},
			wantState: domain.MachineFrozen, wantRuntime: toolqemu.RuntimePaused,
			wantPlan: []string{"pause QEMU execution", "update machine state"},
		},
		{
			name: "unfreeze",
			prepare: func(t *testing.T, fixture startRecoveryFixture) {
				startRecoveryMachine(t, fixture)
				if _, err := fixture.service.Freeze(t.Context(), recoveryMachineID); err != nil {
					t.Fatal(err)
				}
			},
			run: func(ctx context.Context, service MachineService) error {
				_, err := service.Unfreeze(ctx, recoveryMachineID)
				return err
			},
			wantState: domain.MachineRunning, wantRuntime: toolqemu.RuntimeRunning,
			wantPlan: []string{"resume QEMU execution", "update machine state"},
		},
	}

	for _, test := range cases {
		t.Run(test.name, func(t *testing.T) {
			recoverymatrix.Exercise(t, recoverymatrix.Scenario[startRecoveryFixture]{
				New: func(t *testing.T) startRecoveryFixture {
					fixture := newStartRecoveryFixture(t)
					test.prepare(t, fixture)
					return fixture
				},
				Run: func(ctx context.Context, fixture startRecoveryFixture) error {
					return test.run(ctx, fixture.service)
				},
				AcceptRecoveryError: func(err error) bool { return errors.Is(err, ErrInvalidState) },
				Verify: func(t *testing.T, fixture startRecoveryFixture) {
					t.Helper()
					machine, err := fixture.store.Resolve(t.Context(), recoveryMachineID)
					if err != nil {
						t.Fatal(err)
					}
					runtime, exists := fixture.runtime.Machines()[recoveryMachineID]
					if machine.State != test.wantState || !exists || runtime.State != test.wantRuntime {
						t.Fatalf("saved machine = %#v; QEMU runtime = %#v, present = %t", machine, runtime, exists)
					}
					if test.wantState == domain.MachineStopped && machine.Runtime != nil {
						t.Fatalf("stopped machine retained runtime: %#v", machine.Runtime)
					}
					if test.wantState != domain.MachineStopped && machine.Runtime == nil {
						t.Fatal("active machine lost saved runtime")
					}
				},
				WantPlan: test.wantPlan,
			})
		})
	}
}

func startRecoveryMachine(t *testing.T, fixture startRecoveryFixture) {
	t.Helper()
	if _, err := fixture.service.Start(t.Context(), recoveryMachineID); err != nil {
		t.Fatal(err)
	}
}

type restartReconcileBackend struct {
	startEntered chan struct{}
	releaseStart chan struct{}
	releaseOnce  sync.Once
	kills        atomic.Int32
}

func (b *restartReconcileBackend) PrepareStart(context.Context, domain.Machine, domain.NetworkAttachment, backend.StartOptions) (*domain.Runtime, error) {
	return &domain.Runtime{
		Generation: "replacement-generation", Phase: domain.RuntimePrepared,
		PIDFile: "/runtime/replacement/qemu.pid", QMPPath: "/runtime/replacement/qmp.sock",
	}, nil
}

func (b *restartReconcileBackend) Start(context.Context, domain.Machine, domain.NetworkAttachment, backend.StartOptions) (*domain.Runtime, error) {
	close(b.startEntered)
	<-b.releaseStart
	return &domain.Runtime{
		Generation: "replacement-generation", Phase: domain.RuntimeRunning,
		PIDFile: "/runtime/replacement/qemu.pid", QMPPath: "/runtime/replacement/qmp.sock",
		PID: 4242, ProcessStartTime: 73, HostBootID: "host-boot",
	}, nil
}

func (*restartReconcileBackend) Stop(context.Context, domain.Machine) error { return nil }

func (b *restartReconcileBackend) Kill(context.Context, domain.Machine) error {
	b.kills.Add(1)
	return nil
}

func (*restartReconcileBackend) Freeze(context.Context, domain.Machine) error { return nil }

func (*restartReconcileBackend) Unfreeze(context.Context, domain.Machine) error { return nil }

func (b *restartReconcileBackend) release() {
	b.releaseOnce.Do(func() { close(b.releaseStart) })
}

type replacementRuntimeObserver struct{ kills atomic.Int32 }

func (o *replacementRuntimeObserver) Alive(context.Context, domain.Machine) (bool, error) {
	return true, nil
}

func (o *replacementRuntimeObserver) RuntimeIdentity(context.Context, domain.Machine) (domain.ProcessIdentity, bool, error) {
	return domain.ProcessIdentity{PID: 4242, StartTime: 73, HostBootID: "host-boot"}, true, nil
}

func (o *replacementRuntimeObserver) Kill(context.Context, domain.Machine) error {
	o.kills.Add(1)
	return nil
}

func TestForcedRestartSurvivesQueuedRuntimeReconciliationAcrossStores(t *testing.T) {
	directory := t.TempDir()
	restartStore := state.MustNew(directory)
	const concurrentReconciliations = 8
	reconcileStores := make([]*state.Store, concurrentReconciliations)
	for index := range reconcileStores {
		reconcileStores[index] = state.MustNew(directory)
	}
	t.Cleanup(func() {
		closeErrors := []error{restartStore.Close()}
		for _, store := range reconcileStores {
			closeErrors = append(closeErrors, store.Close())
		}
		if err := errors.Join(closeErrors...); err != nil {
			t.Error(err)
		}
	})
	machine := domain.Machine{
		ID: recoveryMachineID, Name: "node", State: domain.MachineRunning,
		Runtime: &domain.Runtime{
			Generation: "original-generation", Phase: domain.RuntimeRunning,
			PIDFile: "/runtime/original/qemu.pid", QMPPath: "/runtime/original/qmp.sock",
			PID: 4141, ProcessStartTime: 72, HostBootID: "host-boot",
		},
	}
	if err := restartStore.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	runtime := &restartReconcileBackend{startEntered: make(chan struct{}), releaseStart: make(chan struct{})}
	defer runtime.release()
	service := NewMachineService(restartStore, nil, runtime, nil)
	restartDone := make(chan error, 1)
	go func() {
		_, err := service.Restart(t.Context(), machine.ID, true)
		restartDone <- err
	}()
	select {
	case <-runtime.startEntered:
	case <-time.After(time.Second):
		t.Fatal("forced restart did not reach the replacement runtime launch")
	}

	pending, err := reconcileStores[0].Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if pending.State != domain.MachineStopped || pending.Runtime == nil || pending.Runtime.Phase != domain.RuntimeLaunching {
		t.Fatalf("machine while replacement launch is blocked = %#v, want stopped with launching runtime", pending)
	}

	observer := &replacementRuntimeObserver{}
	reconcileDone := make(chan error, concurrentReconciliations)
	for _, store := range reconcileStores {
		go func() {
			reconcileDone <- reconcile.New(store, nil, observer).Reconcile(t.Context())
		}()
	}
	for range concurrentReconciliations {
		select {
		case err := <-reconcileDone:
			t.Fatalf("reconciliation completed before the forced restart released its machine claim: %v", err)
		case <-time.After(75 * time.Millisecond):
		}
	}

	runtime.release()
	select {
	case err := <-restartDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("forced restart did not finish")
	}
	for range concurrentReconciliations {
		select {
		case err := <-reconcileDone:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("queued reconciliation did not finish")
		}
	}

	stored, err := restartStore.Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if stored.State != domain.MachineRunning || stored.Runtime == nil || stored.Runtime.Generation != "replacement-generation" {
		t.Fatalf("machine after forced restart and queued reconciliation = %#v, want running replacement runtime", stored)
	}
	if got := runtime.kills.Load(); got != 1 {
		t.Fatalf("lifecycle runtime kills = %d, want only the forced stop of the original runtime", got)
	}
	if got := observer.kills.Load(); got != 0 {
		t.Fatalf("reconciliation killed the replacement runtime %d times", got)
	}
}

type publicationRecoveryFixture struct {
	startRecoveryFixture
	publication domain.PortPublication
}

func newPublicationRecoveryFixture(t *testing.T) publicationRecoveryFixture {
	t.Helper()
	fixture := newStartRecoveryFixture(t)
	if _, err := fixture.store.Update(t.Context(), recoveryMachineID, func(machine *domain.Machine) error {
		machine.AllowEgress = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	startRecoveryMachine(t, fixture)
	return publicationRecoveryFixture{
		startRecoveryFixture: fixture,
		publication: domain.PortPublication{
			ListenAddress: "127.0.0.1", HostPort: 18080, GuestPort: 80, Protocol: "tcp",
		},
	}
}

func TestMachinePublishRecoversAfterEveryDiscoveredAction(t *testing.T) {
	recoverymatrix.Exercise(t, recoverymatrix.Scenario[publicationRecoveryFixture]{
		New: newPublicationRecoveryFixture,
		Run: func(ctx context.Context, fixture publicationRecoveryFixture) error {
			_, err := fixture.service.Publish(ctx, recoveryMachineID, fixture.publication)
			return err
		},
		AcceptRecoveryError: func(err error) bool { return errors.Is(err, ErrPublicationExists) },
		Verify: func(t *testing.T, fixture publicationRecoveryFixture) {
			t.Helper()
			verifyPublicationRecovery(t, fixture, true)
		},
		WantPlan: []string{"publish QEMU port forward", "update machine state"},
	})
}

func TestMachineUnpublishRecoversAfterEveryDiscoveredAction(t *testing.T) {
	recoverymatrix.Exercise(t, recoverymatrix.Scenario[publicationRecoveryFixture]{
		New: func(t *testing.T) publicationRecoveryFixture {
			fixture := newPublicationRecoveryFixture(t)
			if _, err := fixture.service.Publish(t.Context(), recoveryMachineID, fixture.publication); err != nil {
				t.Fatal(err)
			}
			return fixture
		},
		Run: func(ctx context.Context, fixture publicationRecoveryFixture) error {
			_, err := fixture.service.Unpublish(ctx, fixture.publication.HostPort)
			return err
		},
		AcceptRecoveryError: func(err error) bool { return errors.Is(err, ErrPublicationNotFound) },
		Verify: func(t *testing.T, fixture publicationRecoveryFixture) {
			t.Helper()
			verifyPublicationRecovery(t, fixture, false)
		},
		WantPlan: []string{"remove QEMU port forward", "update machine state"},
	})
}

func verifyPublicationRecovery(t *testing.T, fixture publicationRecoveryFixture, want bool) {
	t.Helper()
	machine, err := fixture.store.Resolve(t.Context(), recoveryMachineID)
	if err != nil {
		t.Fatal(err)
	}
	saved := false
	for _, publication := range machine.Publications {
		saved = saved || publication == fixture.publication
	}
	runtime, exists := fixture.runtime.Machines()[recoveryMachineID]
	applied := false
	if exists {
		for _, publication := range runtime.PortForwards {
			applied = applied || publication == (toolqemu.PortForward{
				ListenAddress: fixture.publication.ListenAddress, HostPort: fixture.publication.HostPort,
				GuestPort: fixture.publication.GuestPort, Protocol: fixture.publication.Protocol,
			})
		}
	}
	if saved != want || applied != want {
		t.Fatalf("publication saved/applied = %t/%t, want %t; machine = %#v; runtime = %#v", saved, applied, want, machine, runtime)
	}
}
