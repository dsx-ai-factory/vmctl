// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"context"
	"errors"

	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/network"
	"github.com/nvidia-dev/vmctl/internal/state"
)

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

type Reconciler struct {
	Store    *state.Store
	Network  network.Manager
	Alive    RuntimeAlive
	Observer RuntimeObserver
	Identity RuntimeIdentityObserver
	Launch   RuntimeLaunchObserver
	Cleaner  RuntimeCleaner
}

func New(store *state.Store, manager network.Manager, observers ...RuntimeObserver) Reconciler {
	reconciler := Reconciler{Store: store, Network: manager, Alive: QEMUAlive}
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
	}
	return reconciler
}

func (r Reconciler) Reconcile(ctx context.Context) error {
	if err := r.reconcilePendingRuntimes(ctx); err != nil {
		return err
	}
	machines, err := r.Store.List(ctx)
	if err != nil {
		return err
	}
	alive := r.Alive
	if alive == nil {
		alive = QEMUAlive
	}
	stale := make(map[string]state.RuntimeSnapshot)
	for _, machine := range machines {
		if machine.State == domain.MachineStopped || machine.Runtime == nil {
			continue
		}
		isAlive, aliveErr := alive(machine)
		var identity domain.ProcessIdentity
		if r.Identity != nil {
			identity, isAlive, aliveErr = r.Identity.RuntimeIdentity(ctx, machine)
		} else if r.Observer != nil {
			isAlive, aliveErr = r.Observer.Alive(ctx, machine)
		}
		if aliveErr != nil {
			var identityMismatch *toolqemu.ProcessIdentityError
			if !errors.As(aliveErr, &identityMismatch) {
				return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine runtime could not be inspected during reconciliation", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: aliveErr}
			}
			isAlive = false
		}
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
				_, updateErr := r.Store.CompareAndSwapMachineRuntimeIdentity(ctx, machine.ID, machine.Runtime.PIDFile, identity)
				if updateErr != nil {
					return &diagnostic.Error{
						Code: diagnostic.CodeUnavailable, Summary: "machine runtime process identity could not be saved during reconciliation",
						Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: updateErr,
					}
				}
			}
			continue
		}
		stale[machine.ID] = state.RuntimeSnapshot{
			PIDFile: machine.Runtime.PIDFile, PID: machine.Runtime.PID,
			ProcessStartTime: machine.Runtime.ProcessStartTime, HostBootID: machine.Runtime.HostBootID,
		}
		if r.Network != nil {
			attachment := domain.NetworkAttachment{NamespacePID: machine.Runtime.NamespacePID}
			for _, nic := range machine.Runtime.NICs {
				attachment.NICs = append(attachment.NICs, domain.NICAttachment{NetworkID: nic.NetworkID, Tap: nic.Tap, NamespacePID: nic.NamespacePID})
			}
			if err := r.Network.Release(ctx, attachment); err != nil {
				return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "stale machine runtime could not be reconciled", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "stage", Value: "release machine networking"}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}}, Hint: "inspect the machine and its network interfaces before retrying", Cause: err}
			}
		}
	}
	if len(stale) == 0 {
		return nil
	}
	reconciled, err := r.Store.ReconcileRuntimes(ctx, stale)
	if err == nil {
		return nil
	}
	fields := []diagnostic.Field{{Label: "saved state", Value: "running"}, {Label: "observed runtime state", Value: "stopped"}}
	if len(reconciled) == 1 {
		fields = append([]diagnostic.Field{{Label: "machine", Value: reconciled[0].Name}}, fields...)
	}
	return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "stale machine runtime was cleaned but its saved state could not be updated", Fields: fields, Hint: "resolve the state database problem and retry machine inspection", Cause: err}
}

func (r Reconciler) reconcilePendingRuntimes(ctx context.Context) error {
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

func (r Reconciler) withMachineOperationClaim(ctx context.Context, machineID string, reconcile func() error) (returnErr error) {
	release, err := r.Store.ClaimMachineOperation(ctx, machineID)
	if err != nil {
		return err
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

func (r Reconciler) reconcilePendingRuntime(ctx context.Context, machineID string) error {
	machine, err := r.Store.Resolve(ctx, machineID)
	if err != nil {
		return err
	}
	if machine.State != domain.MachineStopped || machine.Runtime == nil {
		return nil
	}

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
			swapped, updateErr := r.Store.CompareAndSwapMachineRuntimeIdentity(ctx, machine.ID, machine.Runtime.PIDFile, identity)
			if updateErr != nil {
				return &diagnostic.Error{
					Code: diagnostic.CodeUnavailable, Summary: "pending machine runtime process identity could not be saved during reconciliation",
					Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: updateErr,
				}
			}
			if !swapped {
				return &diagnostic.Error{
					Code: diagnostic.CodeConflict, Summary: "pending machine runtime changed during reconciliation",
					Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
					Hint:   "retry machine runtime reconciliation",
				}
			}
			machine.Runtime.PID = identity.PID
			machine.Runtime.ProcessStartTime = identity.StartTime
			machine.Runtime.HostBootID = identity.HostBootID
		}
		if r.Cleaner == nil {
			return &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "pending machine runtime cannot be cleaned during reconciliation",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
				Hint:   "retry with the QEMU runtime cleanup provider available",
			}
		}
		if err := r.Cleaner.Kill(ctx, machine); err != nil {
			return &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "pending machine runtime could not be stopped during reconciliation",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: err,
			}
		}
	}

	if r.Network != nil {
		if err := r.Network.Release(ctx, runtimeAttachment(machine.Runtime)); err != nil {
			return &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "pending machine runtime networking could not be released during reconciliation",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: err,
			}
		}
	}
	snapshot := state.RuntimeSnapshot{
		PIDFile: machine.Runtime.PIDFile, PID: machine.Runtime.PID,
		ProcessStartTime: machine.Runtime.ProcessStartTime, HostBootID: machine.Runtime.HostBootID,
	}
	reconciled, err := r.Store.ReconcileRuntimes(ctx, map[string]state.RuntimeSnapshot{machine.ID: snapshot})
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

func runtimeAttachment(runtime *domain.Runtime) domain.NetworkAttachment {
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
