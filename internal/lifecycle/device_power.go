// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package lifecycle

import (
	"context"
	"errors"

	"github.com/NVIDIA/vmctl/internal/backend"
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/identifier"
)

type ActiveDevicePowerConflict struct {
	Operation domain.PowerOperation
	Problem   *diagnostic.Error
}

func (e *ActiveDevicePowerConflict) Error() string { return e.Problem.Error() }
func (e *ActiveDevicePowerConflict) Unwrap() error { return e.Problem }

// EnsureDeviceOn rechecks scoped authority under the same machine claim used
// by start, shutdown, restart and removal. The caller also holds its stack claim.
func (s MachineService) EnsureDeviceOn(ctx context.Context, target string, authorize func(context.Context) error) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(id string) (domain.Machine, error) {
		if authorize == nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "device power authorization is unavailable"}
		}
		if err := authorize(ctx); err != nil {
			return domain.Machine{}, err
		}
		machine, err := s.store.Resolve(ctx, id)
		if err != nil {
			return domain.Machine{}, err
		}
		if pending, ok := s.store.(interface {
			ActivePowerOperation(context.Context, string) (domain.PowerOperation, error)
		}); ok {
			active, err := pending.ActivePowerOperation(ctx, id)
			if err == nil {
				return domain.Machine{}, &ActiveDevicePowerConflict{active, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device power request conflicts with an active management operation"}}
			}
			if !errors.Is(err, identifier.ErrNotFound) {
				return domain.Machine{}, err
			}
		}
		if machine.BootIntent != nil || machine.Runtime != nil && machine.Runtime.Phase != domain.RuntimeRunning {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device power request conflicts with a machine transition"}
		}
		if machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen {
			return machine, nil
		}
		return s.start(ctx, id)
	})
}

// UseDeviceMachine revalidates device authority while holding the target claim.
// Read callbacks may open a managed console or observe power; they cannot
// supply another target. Reset uses the same durable restart path as the CLI.
func (s MachineService) UseDeviceMachine(ctx context.Context, target string, authorize func(context.Context) error, action string, use func(context.Context, domain.Machine) error) (domain.Machine, error) {
	if action == "console" || action == "observe_state" {
		// A device's long-lived IPC connection has no operation deadline. Never
		// let a stalled QMP observation retain the machine claim indefinitely.
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, s.transitions.config().RuntimeObservationTimeout)
		defer cancel()
	}
	return withExistingMachineOperationClaim(ctx, s.store, target, func(id string) (domain.Machine, error) {
		if authorize == nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "device lifecycle authorization is unavailable"}
		}
		if err := authorize(ctx); err != nil {
			return domain.Machine{}, err
		}
		machine, err := s.store.Resolve(ctx, id)
		if err != nil {
			return domain.Machine{}, err
		}
		if action == "reset" || action == "power_off" {
			if pending, ok := s.store.(interface {
				ActivePowerOperation(context.Context, string) (domain.PowerOperation, error)
			}); ok {
				active, err := pending.ActivePowerOperation(ctx, id)
				if err == nil {
					return domain.Machine{}, &ActiveDevicePowerConflict{active, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device power control conflicts with an active management operation", Fields: []diagnostic.Field{{Label: "operation", Value: action}}}}
				}
				if !errors.Is(err, identifier.ErrNotFound) {
					return domain.Machine{}, err
				}
			}
			if machine.BootIntent != nil || machine.Runtime != nil && machine.Runtime.Phase != domain.RuntimeRunning {
				return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device power control conflicts with a machine transition", Fields: []diagnostic.Field{{Label: "operation", Value: action}}}
			}
			if action == "power_off" {
				if machine.State == domain.MachineStopped && machine.Runtime == nil && machine.DesiredState == domain.MachineStopped && machine.ForceStopID == "" {
					return machine, nil
				}
				request, err := identifier.NewCompact()
				if err != nil {
					return domain.Machine{}, err
				}
				// Recovery owns a pending force-stop after a failed kill. A device
				// retry conflicts until recovery completes that request.
				if err := s.store.RequestDevicePowerOff(ctx, id, request); err != nil {
					return domain.Machine{}, err
				}
				return s.applyForceStopClaimed(ctx, id, request)
			}
			if _, err := s.beginRestart(ctx, id, true); err != nil {
				return domain.Machine{}, err
			}
			return s.resumeRestart(ctx, id)
		}
		if action != "console" && action != "observe_state" {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device chip operation is unsupported", Fields: []diagnostic.Field{{Label: "operation", Value: action}}}
		}
		if machine.Runtime != nil {
			observer, ok := s.transitions.Backend.(backend.BootRecovery)
			if !ok {
				return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device chip power observation is unavailable"}
			}
			observation, err := observer.ObserveBoot(ctx, machine)
			if err != nil {
				return domain.Machine{}, err
			}
			switch observation.State {
			case backend.BootAbsent:
				machine.State = domain.MachineStopped
				machine.Runtime = nil
			case backend.BootPaused:
				machine.State = domain.MachineFrozen
			case backend.BootExecuting:
				machine.State = domain.MachineRunning
			default:
				return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device chip power observation is invalid"}
			}
		}
		if err := use(ctx, machine); err != nil {
			return domain.Machine{}, err
		}
		return machine, nil
	})
}
