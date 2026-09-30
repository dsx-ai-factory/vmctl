// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"fmt"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/bootselection"
	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/logging"
	"github.com/nvidia-dev/vmctl/internal/network"
)

// RecoveryStore exposes the atomic state operations needed by machine recovery.
// External effect ordering and recovery decisions belong to MachineService.
type RecoveryStore interface {
	List(context.Context) ([]domain.Machine, error)
	MachineByID(context.Context, string) (domain.Machine, error)
	Update(context.Context, string, func(*domain.Machine) error) (domain.Machine, error)
	TryClaimMachineOperation(context.Context, string) (func() error, bool, error)
	CompareAndSwapMachineRuntimeIdentity(context.Context, string, string, string, domain.ProcessIdentity) (bool, error)
	PreparePendingRuntimeCleanup(context.Context, string, domain.RuntimeSnapshot, domain.ProcessIdentity) (bool, error)
	ReconcileRuntimes(context.Context, map[string]domain.RuntimeSnapshot) ([]domain.Machine, error)
}

type RuntimeAlive func(domain.Machine) (bool, error)

type RuntimeObserver interface {
	Alive(context.Context, domain.Machine) (bool, error)
}

type RuntimeIdentityObserver interface {
	RuntimeIdentity(context.Context, domain.Machine) (domain.ProcessIdentity, bool, error)
}

type RuntimeLaunchObserver interface {
	RuntimeLaunchPresent(context.Context, domain.Machine) (bool, error)
}

type RuntimeCleaner interface {
	Kill(context.Context, domain.Machine) error
}

type RestartReconciler func(context.Context, string) error

type machineRecovery struct {
	Store    RecoveryStore
	Network  network.Manager
	Alive    RuntimeAlive
	Observer RuntimeObserver
	Identity RuntimeIdentityObserver
	Launch   RuntimeLaunchObserver
	Cleaner  RuntimeCleaner
	Discover backend.RuntimeDiscoverer
	Restart  RestartReconciler
}

func newMachineRecovery(store RecoveryStore, manager network.Manager, observers ...RuntimeObserver) machineRecovery {
	reconciler := machineRecovery{Store: store, Network: manager, Alive: QEMUAlive}
	if len(observers) != 0 {
		reconciler.Observer = observers[0]
		if identity, ok := observers[0].(RuntimeIdentityObserver); ok {
			reconciler.Identity = identity
		}
		if launch, ok := observers[0].(RuntimeLaunchObserver); ok {
			reconciler.Launch = launch
		}
		if cleaner, ok := observers[0].(RuntimeCleaner); ok {
			reconciler.Cleaner = cleaner
		}
		if discoverer, ok := observers[0].(backend.RuntimeDiscoverer); ok {
			reconciler.Discover = discoverer
		}
	}
	return reconciler
}

func (r machineRecovery) Reconcile(ctx context.Context) error {
	if err := r.reconcileRestarts(ctx); err != nil {
		return err
	}
	if err := r.reconcileMissingRuntimes(ctx); err != nil {
		return err
	}
	if err := r.reconcilePendingRuntimes(ctx); err != nil {
		return err
	}
	machines, err := r.Store.List(ctx)
	if err != nil {
		return err
	}
	for _, machine := range machines {
		if machine.State == domain.MachineStopped || machine.Runtime == nil {
			continue
		}
		if err := r.withMachineOperationClaim(ctx, machine.ID, func() error {
			return r.reconcileRunningRuntime(ctx, machine.ID)
		}); err != nil {
			return err
		}
	}
	return nil
}

// ReconcileMachine repairs one exact machine without walking or claiming
// unrelated catalog entries. Process-exit notifications use this path so
// recovery cost does not grow with the number of VMs in the state directory.
func (r machineRecovery) ReconcileMachine(ctx context.Context, machineID string) error {
	machine, err := r.Store.MachineByID(ctx, machineID)
	if err != nil {
		return err
	}
	if bootselection.AwaitingReview(machine) {
		return nil
	}
	if machine.Restart != nil {
		if r.Restart == nil {
			return &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "durable machine restart cannot be reconciled",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
				Hint:   "retry with machine restart recovery available",
			}
		}
		return r.Restart(ctx, machine.ID)
	}
	restartAppeared := false
	err = r.withMachineOperationClaim(ctx, machine.ID, func() error {
		current, resolveErr := r.Store.MachineByID(ctx, machine.ID)
		if resolveErr != nil {
			return resolveErr
		}
		switch {
		case current.Restart != nil:
			restartAppeared = true
			return nil
		case current.Runtime == nil:
			return r.reconcileMissingRuntime(ctx, current.ID)
		case current.State == domain.MachineStopped:
			return r.reconcilePendingRuntime(ctx, current.ID)
		default:
			return r.reconcileRunningRuntime(ctx, current.ID)
		}
	})
	if err != nil || !restartAppeared {
		return err
	}
	if r.Restart == nil {
		return &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "durable machine restart cannot be reconciled",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
			Hint:   "retry with machine restart recovery available",
		}
	}
	return r.Restart(ctx, machine.ID)
}

func (r machineRecovery) reconcileRestarts(ctx context.Context) error {
	machines, err := r.Store.List(ctx)
	if err != nil {
		return err
	}
	for _, machine := range machines {
		if machine.Restart == nil || bootselection.AwaitingReview(machine) {
			continue
		}
		if r.Restart == nil {
			return &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "durable machine restart cannot be reconciled",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
				Hint:   "retry with machine restart recovery available",
			}
		}
		if err := r.Restart(ctx, machine.ID); err != nil {
			return err
		}
	}
	return nil
}

func (r machineRecovery) reconcileMissingRuntimes(ctx context.Context) error {
	machines, err := r.Store.List(ctx)
	if err != nil {
		return err
	}
	for _, machine := range machines {
		if machine.Runtime != nil {
			continue
		}
		if err := r.withMachineOperationClaim(ctx, machine.ID, func() error {
			return r.reconcileMissingRuntime(ctx, machine.ID)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r machineRecovery) reconcileMissingRuntime(ctx context.Context, machineID string) error {
	machine, err := r.Store.MachineByID(ctx, machineID)
	if err != nil {
		return err
	}
	if machine.Runtime != nil {
		return nil
	}
	if r.Discover == nil {
		if machine.State == domain.MachineStopped {
			return nil
		}
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine runtime state is unknown", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "reason", Value: "runtime discovery is unavailable"}}, Hint: "retry with the QEMU runtime discovery provider available"}
	}
	discovered, err := r.Discover.DiscoverRuntimes(ctx, machine)
	if err != nil {
		return err
	}
	if len(discovered) == 0 {
		if machine.State == domain.MachineStopped {
			return nil
		}
		return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "saved machine state has no discoverable runtime", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "absent"}}, Hint: "inspect the state database and machine runtime directory before retrying"}
	}
	if len(discovered) == 1 && discovered[0].Alive {
		return r.adoptDiscoveredRuntime(ctx, machine, discovered[0])
	}
	fields := []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "discovered runtimes", Value: fmt.Sprint(len(discovered))}}
	if len(discovered) == 1 {
		fields = append(fields,
			diagnostic.Field{Label: "runtime generation", Value: discovered[0].Runtime.Generation},
			diagnostic.Field{Label: "PID file", Value: discovered[0].Runtime.PIDFile},
			diagnostic.Field{Label: "observed PID", Value: fmt.Sprint(discovered[0].Runtime.PID)},
		)
	}
	return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "machine has an orphaned runtime", Fields: fields, Hint: "inspect the machine runtime directory before retrying"}
}

func (r machineRecovery) adoptDiscoveredRuntime(ctx context.Context, machine domain.Machine, discovered backend.RuntimeDiscovery) error {
	if machine.PendingMediaBoot != nil || machine.MediaBootAttempt != nil && machine.MediaBootAttempt.State == domain.MediaBootUncertain {
		return bootselection.Uncertain(machine)
	}
	runtime := discovered.Runtime
	identity := domain.ProcessIdentity{PID: runtime.PID, StartTime: runtime.ProcessStartTime, HostBootID: runtime.HostBootID}
	if runtime.Generation == "" || runtime.PIDFile == "" || runtime.QMPPath == "" || !identity.Complete() {
		return &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "discovered machine runtime cannot be adopted safely",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: runtime.Generation}},
			Hint:   "inspect the discovered runtime identity and locator before retrying",
		}
	}
	runtime.Phase = domain.RuntimeRunning
	if runtime.BootID == "" {
		runtime.BootID = "recovered-" + runtime.Generation
	}
	if runtime.MaxNICSlots == 0 {
		runtime.MaxNICSlots = machine.MaxNICSlots
	}
	_, err := r.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.Runtime != nil {
			return fmt.Errorf("machine runtime appeared while adopting generation %s", runtime.Generation)
		}
		current.Runtime = &runtime
		current.State = domain.MachineRunning
		current.Restart = nil
		current.PendingBootOnceNetwork = false
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
	if err == nil {
		machine.State = domain.MachineRunning
		machine.Runtime = &runtime
		arguments := []any{"machine", machine.Name, "machine_id", machine.ID, "runtime_generation", runtime.Generation, "pid_file", runtime.PIDFile}
		arguments = append(arguments, logging.ProcessIdentity("runtime", runtime.PID, runtime.ProcessStartTime, runtime.HostBootID)...)
		logging.Debug(ctx, "discovered machine runtime adopted", arguments...)
		return nil
	}
	observed, observeErr := r.Store.MachineByID(context.WithoutCancel(ctx), machine.ID)
	if observeErr == nil && observed.State == domain.MachineRunning && observed.Runtime != nil &&
		observed.Runtime.Generation == runtime.Generation {
		return nil
	}
	return diagnostic.WithRelated(err, observeErr)
}

func (r machineRecovery) reconcileRunningRuntime(ctx context.Context, machineID string) error {
	machine, err := r.Store.MachineByID(ctx, machineID)
	if err != nil {
		return err
	}
	if machine.State == domain.MachineStopped || machine.Runtime == nil {
		return nil
	}
	arguments := []any{"machine", machine.Name, "machine_id", machine.ID, "pid_file", machine.Runtime.PIDFile, "saved_state", machine.State}
	arguments = append(arguments, logging.ProcessIdentity("saved", machine.Runtime.PID, machine.Runtime.ProcessStartTime, machine.Runtime.HostBootID)...)
	logging.Debug(ctx, "running machine runtime reconciliation started", arguments...)
	alive := r.Alive
	if alive == nil {
		alive = QEMUAlive
	}
	isAlive, aliveErr := alive(machine)
	var identity domain.ProcessIdentity
	if r.Identity != nil {
		identity, isAlive, aliveErr = r.Identity.RuntimeIdentity(ctx, machine)
	} else if r.Observer != nil {
		isAlive, aliveErr = r.Observer.Alive(ctx, machine)
	}
	if aliveErr != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine runtime could not be inspected during reconciliation", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: aliveErr}
	}
	observedArguments := []any{"machine", machine.Name, "machine_id", machine.ID, "pid_file", machine.Runtime.PIDFile, "alive", isAlive}
	observedArguments = append(observedArguments, logging.ProcessIdentity("observed", identity.PID, identity.StartTime, identity.HostBootID)...)
	logging.Debug(ctx, "running machine runtime reconciliation observed identity", observedArguments...)
	if isAlive {
		if r.Identity != nil && !identity.Complete() {
			return &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "machine runtime process identity is incomplete during reconciliation",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
				Hint:   "inspect the saved QEMU runtime before retrying",
			}
		}
		saved := domain.ProcessIdentity{PID: machine.Runtime.PID, StartTime: machine.Runtime.ProcessStartTime, HostBootID: machine.Runtime.HostBootID}
		if !saved.Complete() && identity.Complete() {
			_, updateErr := r.Store.CompareAndSwapMachineRuntimeIdentity(ctx, machine.ID, machine.Runtime.Generation, machine.Runtime.PIDFile, identity)
			if updateErr != nil {
				return &diagnostic.Error{
					Code: diagnostic.CodeUnavailable, Summary: "machine runtime process identity could not be saved during reconciliation",
					Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: updateErr,
				}
			}
			machine.Runtime.PID = identity.PID
			machine.Runtime.ProcessStartTime = identity.StartTime
			machine.Runtime.HostBootID = identity.HostBootID
		}
		if machine.Runtime.Phase == domain.RuntimeRunning {
			return nil
		}
		if machine.Runtime.Phase != domain.RuntimeCleaning {
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "saved machine state and runtime phase disagree", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "runtime phase", Value: string(machine.Runtime.Phase)}}, Hint: "inspect the machine runtime before retrying"}
		}
		if r.Cleaner == nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "cleaning machine runtime cannot be terminated during reconciliation", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: machine.Runtime.Generation}}, Hint: "retry with the QEMU runtime cleanup provider available"}
		}
		if err := r.Cleaner.Kill(ctx, machine); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "cleaning machine runtime could not be stopped during reconciliation", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: machine.Runtime.Generation}}, Cause: err}
		}
	}
	snapshot := domain.RuntimeSnapshot{
		Generation: machine.Runtime.Generation, Phase: machine.Runtime.Phase, PIDFile: machine.Runtime.PIDFile, PID: machine.Runtime.PID,
		ProcessStartTime: machine.Runtime.ProcessStartTime, HostBootID: machine.Runtime.HostBootID,
	}
	if r.Network != nil {
		if err := r.Network.Release(ctx, recoveryRuntimeAttachment(machine.Runtime)); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "stale machine runtime could not be reconciled", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "stage", Value: "release machine networking"}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}}, Hint: "inspect the machine and its network interfaces before retrying", Cause: err}
		}
	}
	_, err = r.Store.ReconcileRuntimes(ctx, map[string]domain.RuntimeSnapshot{machine.ID: snapshot})
	if err == nil {
		return nil
	}
	return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "stale machine runtime was cleaned but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: "running"}, {Label: "observed runtime state", Value: "stopped"}}, Hint: "resolve the state database problem and retry machine inspection", Cause: err}
}

func (r machineRecovery) reconcilePendingRuntimes(ctx context.Context) error {
	machines, err := r.Store.List(ctx)
	if err != nil {
		return err
	}
	for _, machine := range machines {
		if machine.State != domain.MachineStopped || machine.Runtime == nil {
			continue
		}
		if err := r.withMachineOperationClaim(ctx, machine.ID, func() error {
			return r.reconcilePendingRuntime(ctx, machine.ID)
		}); err != nil {
			return err
		}
	}
	return nil
}

func (r machineRecovery) withMachineOperationClaim(ctx context.Context, machineID string, reconcile func() error) (returnErr error) {
	release, acquired, err := r.Store.TryClaimMachineOperation(ctx, machineID)
	if err != nil {
		return err
	}
	if !acquired {
		logging.Debug(ctx, "machine runtime reconciliation skipped active operation", "machine_id", machineID)
		return nil
	}
	defer func() {
		releaseErr := release()
		if returnErr == nil {
			returnErr = releaseErr
		} else {
			returnErr = diagnostic.WithRelated(returnErr, releaseErr)
		}
	}()
	return reconcile()
}

func (r machineRecovery) reconcilePendingRuntime(ctx context.Context, machineID string) error {
	machine, err := r.Store.MachineByID(ctx, machineID)
	if err != nil {
		return err
	}
	if machine.State != domain.MachineStopped || machine.Runtime == nil {
		return nil
	}
	if bootselection.AwaitingReview(machine) {
		// Preserve the locator and observable attempt for BMC review. Ordinary
		// inspection must remain usable while automatic recovery is withheld.
		return nil
	}
	arguments := []any{"machine", machine.Name, "machine_id", machine.ID, "pid_file", machine.Runtime.PIDFile, "saved_state", machine.State}
	arguments = append(arguments, logging.ProcessIdentity("saved", machine.Runtime.PID, machine.Runtime.ProcessStartTime, machine.Runtime.HostBootID)...)
	logging.Debug(ctx, "pending machine runtime reconciliation started", arguments...)

	savedIdentity := domain.ProcessIdentity{
		PID: machine.Runtime.PID, StartTime: machine.Runtime.ProcessStartTime, HostBootID: machine.Runtime.HostBootID,
	}
	identity := savedIdentity
	alive := false
	if r.Identity != nil {
		identity, alive, err = r.Identity.RuntimeIdentity(ctx, machine)
	} else if r.Observer != nil {
		alive, err = r.Observer.Alive(ctx, machine)
	} else {
		alive, err = QEMUAlive(machine)
	}
	if err != nil {
		return &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "pending machine runtime could not be inspected during reconciliation",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: err,
		}
	}
	observedArguments := []any{"machine", machine.Name, "machine_id", machine.ID, "pid_file", machine.Runtime.PIDFile, "alive", alive}
	observedArguments = append(observedArguments, logging.ProcessIdentity("observed", identity.PID, identity.StartTime, identity.HostBootID)...)
	logging.Debug(ctx, "pending machine runtime reconciliation observed identity", observedArguments...)
	if !alive && !savedIdentity.Complete() && r.Launch != nil {
		present, launchErr := r.Launch.RuntimeLaunchPresent(ctx, machine)
		if launchErr != nil {
			return &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "pending machine runtime launch could not be inspected during reconciliation",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: launchErr,
			}
		}
		if present {
			return nil
		}
	}
	if alive {
		if !identity.Complete() {
			return &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "pending machine runtime process identity is incomplete during reconciliation",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
				Hint:   "inspect the pending QEMU runtime before retrying",
			}
		}
		if !savedIdentity.Complete() {
			swapped, updateErr := r.Store.CompareAndSwapMachineRuntimeIdentity(ctx, machine.ID, machine.Runtime.Generation, machine.Runtime.PIDFile, identity)
			if updateErr != nil {
				return &diagnostic.Error{
					Code: diagnostic.CodeUnavailable, Summary: "pending machine runtime process identity could not be saved during reconciliation",
					Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: updateErr,
				}
			}
			if !swapped {
				current, resolveErr := r.Store.MachineByID(ctx, machine.ID)
				if resolveErr == nil && (current.State != domain.MachineStopped || current.Runtime == nil || current.Runtime.Generation != machine.Runtime.Generation) {
					return nil
				}
				return &diagnostic.Error{
					Code: diagnostic.CodeConflict, Summary: "pending machine runtime changed during reconciliation",
					Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
					Hint:   "retry machine runtime reconciliation", Cause: resolveErr,
				}
			}
			machine.Runtime.PID = identity.PID
			machine.Runtime.ProcessStartTime = identity.StartTime
			machine.Runtime.HostBootID = identity.HostBootID
			savedIdentity = identity
		}
		if r.Cleaner == nil {
			return &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "pending machine runtime cannot be cleaned during reconciliation",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
				Hint:   "retry with the QEMU runtime cleanup provider available",
			}
		}
	}

	cleanupIdentity := savedIdentity
	if alive {
		cleanupIdentity = identity
	}
	expected := domain.RuntimeSnapshot{
		Generation: machine.Runtime.Generation, Phase: machine.Runtime.Phase, PIDFile: machine.Runtime.PIDFile,
		PID: savedIdentity.PID, ProcessStartTime: savedIdentity.StartTime, HostBootID: savedIdentity.HostBootID,
	}
	prepared, prepareErr := r.Store.PreparePendingRuntimeCleanup(ctx, machine.ID, expected, cleanupIdentity)
	if prepareErr != nil {
		return &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "pending machine runtime cleanup could not be prepared during reconciliation",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: prepareErr,
		}
	}
	if !prepared {
		current, resolveErr := r.Store.MachineByID(ctx, machine.ID)
		if resolveErr == nil && (current.State != domain.MachineStopped || current.Runtime == nil || current.Runtime.Generation != machine.Runtime.Generation) {
			return nil
		}
		return &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "pending machine runtime changed during reconciliation",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
			Hint:   "retry machine runtime reconciliation", Cause: resolveErr,
		}
	}
	machine.Runtime.Phase = domain.RuntimeCleaning
	machine.Runtime.PID = cleanupIdentity.PID
	machine.Runtime.ProcessStartTime = cleanupIdentity.StartTime
	machine.Runtime.HostBootID = cleanupIdentity.HostBootID
	if alive {
		if err := r.Cleaner.Kill(ctx, machine); err != nil {
			return &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "pending machine runtime could not be stopped during reconciliation",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: err,
			}
		}
	}

	if r.Network != nil {
		if err := r.Network.Release(ctx, recoveryRuntimeAttachment(machine.Runtime)); err != nil {
			return &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "pending machine runtime networking could not be released during reconciliation",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: err,
			}
		}
	}
	snapshot := domain.RuntimeSnapshot{
		Generation: machine.Runtime.Generation, Phase: machine.Runtime.Phase, PIDFile: machine.Runtime.PIDFile, PID: machine.Runtime.PID,
		ProcessStartTime: machine.Runtime.ProcessStartTime, HostBootID: machine.Runtime.HostBootID,
	}
	reconciled, err := r.Store.ReconcileRuntimes(ctx, map[string]domain.RuntimeSnapshot{machine.ID: snapshot})
	if err != nil {
		return &diagnostic.Error{
			Code: diagnostic.CodeInternal, Summary: "pending machine runtime was cleaned but its saved state could not be updated",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
			Hint:   "resolve the state database problem and retry machine inspection", Cause: err,
		}
	}
	if len(reconciled) != 1 {
		return &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "pending machine runtime changed during reconciliation",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
			Hint:   "retry machine runtime reconciliation",
		}
	}
	return nil
}

func recoveryRuntimeAttachment(runtime *domain.Runtime) domain.NetworkAttachment {
	attachment := domain.NetworkAttachment{NamespacePID: runtime.NamespacePID}
	for _, nic := range runtime.NICs {
		attachment.NICs = append(attachment.NICs, domain.NICAttachment{
			AttachmentID: nic.AttachmentID, Slot: nic.Slot, NetworkID: nic.NetworkID,
			Tap: nic.Tap, NamespacePID: nic.NamespacePID,
		})
	}
	return attachment
}

func QEMUAlive(machine domain.Machine) (bool, error) {
	if machine.Runtime == nil || machine.Runtime.PIDFile == "" {
		return false, nil
	}
	return toolqemu.ProcessAlive(machine.Runtime.PIDFile)
}

// Recovery is the lifecycle capability consumed by reconciliation schedulers.
// Recover operates on an exact canonical ID and never replays caller intent.
type Recovery interface {
	Recover(context.Context, string) error
	RecoverAll(context.Context) error
}

var _ Recovery = MachineService{}

func (s MachineService) recovery() machineRecovery {
	var observers []RuntimeObserver
	if observer, ok := s.transitions.Backend.(RuntimeObserver); ok {
		observers = append(observers, observer)
	}
	recovery := newMachineRecovery(s.store, s.transitions.Network, observers...)
	recovery.Restart = func(ctx context.Context, id string) error {
		_, err := s.ReconcileRestart(ctx, id)
		return err
	}
	return recovery
}

// Recover repairs one machine using its saved intent and observed process identity.
// It skips an active claim and preserves uncertain one-shot boot attempts.
func (s MachineService) Recover(ctx context.Context, id string) error {
	return s.recovery().ReconcileMachine(ctx, id)
}

// RecoverAll retains restart, orphan, pending-launch and running-runtime ordering.
func (s MachineService) RecoverAll(ctx context.Context) error {
	return s.recovery().Reconcile(ctx)
}
