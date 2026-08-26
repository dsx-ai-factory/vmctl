// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"context"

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

type Reconciler struct {
	Store    *state.Store
	Network  network.Manager
	Alive    RuntimeAlive
	Observer RuntimeObserver
	Identity RuntimeIdentityObserver
}

func New(store *state.Store, manager network.Manager, observers ...RuntimeObserver) Reconciler {
	reconciler := Reconciler{Store: store, Network: manager, Alive: QEMUAlive}
	if len(observers) != 0 {
		reconciler.Observer = observers[0]
		if identity, ok := observers[0].(RuntimeIdentityObserver); ok {
			reconciler.Identity = identity
		}
	}
	return reconciler
}

func (r Reconciler) Reconcile(ctx context.Context) error {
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
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine runtime could not be inspected during reconciliation", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: aliveErr}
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

func QEMUAlive(machine domain.Machine) (bool, error) {
	if machine.Runtime == nil || machine.Runtime.PIDFile == "" {
		return false, nil
	}
	return toolqemu.ProcessAlive(machine.Runtime.PIDFile)
}
