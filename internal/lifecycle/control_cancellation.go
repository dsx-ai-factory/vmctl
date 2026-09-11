// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/invocation"
)

func (s MachineService) withMachineControl(ctx context.Context, target string, force bool, operation func(context.Context, string) (domain.Machine, error)) (domain.Machine, error) {
	return s.withMachineControlContext(ctx, target, force, func(ctx context.Context, machineID string) (domain.Machine, error) {
		coordinator, coordinated := s.store.(machineControlContextStore)
		machine, err := withMachineOperationClaim(ctx, s.store, machineID, func(machineID string) (domain.Machine, error) {
			machine, err := operation(ctx, machineID)
			if coordinated && (err == nil || !errors.Is(context.Cause(ctx), invocation.ErrClientDisconnected)) {
				coordinator.MachineControlClaimed(ctx)
			}
			return machine, err
		})
		if !force || !coordinated || !errors.Is(context.Cause(ctx), invocation.ErrClientDisconnected) || !coordinator.MachineControlNeedsCleanup(ctx) {
			return machine, err
		}
		// Registration already interrupted graceful work. If this client leaves
		// before accepting it, relinquish that work while registration still
		// prevents new graceful waiters from getting ahead of the cleanup.
		finalizeCtx, cancel := s.transitions.transitionFinalizationContext(ctx)
		defer cancel()
		_, cleanupErr := withMachineOperationClaim(finalizeCtx, s.store, machineID, func(machineID string) (domain.Machine, error) {
			if !coordinator.MachineControlNeedsCleanup(ctx) {
				return domain.Machine{}, nil
			}
			cleaned, cleanupErr := s.clearRestartIntent(finalizeCtx, machineID, true)
			if cleanupErr == nil {
				coordinator.MachineControlClaimed(ctx)
			}
			return cleaned, cleanupErr
		})
		return machine, diagnostic.WithRelated(err, cleanupErr)
	})
}

func (s MachineService) withMachineControlContext(ctx context.Context, target string, force bool, operation func(context.Context, string) (domain.Machine, error)) (domain.Machine, error) {
	if s.store == nil {
		return operation(ctx, target)
	}
	machine, err := s.store.Resolve(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	if coordinator, ok := s.store.(machineControlContextStore); ok {
		controlCtx, done, err := coordinator.MachineControlContext(ctx, machine.ID, force)
		if err != nil {
			return domain.Machine{}, err
		}
		defer done()
		ctx = controlCtx
	}
	return operation(ctx, machine.ID)
}

// clearRestartIntent runs while the machine claim is held. Runtime locators
// remain available for exact cleanup of a replacement whose launch was
// interrupted. A disconnected graceful restart relinquishes the shutdown
// policy for its original runtime; an already delivered powerdown cannot be
// undone, but reconciliation must not turn that cancellation into a force kill.
func (s MachineService) clearRestartIntent(ctx context.Context, machineID string, relinquishShutdown bool) (domain.Machine, error) {
	return s.transitions.Store.Update(ctx, machineID, func(current *domain.Machine) error {
		if current.Restart == nil {
			return nil
		}
		original := current.State == domain.MachineRunning || current.State == domain.MachineFrozen
		if original || current.Runtime == nil || current.Runtime.Phase == domain.RuntimePrepared || current.Restart.MediaBoot != nil {
			if current.PendingMediaBoot == nil && !current.PendingBootOnceNetwork {
				current.PendingMediaBoot = current.Restart.MediaBoot
				current.PendingBootOnceNetwork = current.Restart.BootOnceNetwork
			}
		}
		if relinquishShutdown && original && current.Runtime != nil && current.Runtime.Phase == domain.RuntimeCleaning {
			current.Runtime = cloneRuntime(current.Runtime)
			current.Runtime.Phase = domain.RuntimeRunning
		}
		current.Restart = nil
		return nil
	})
}

// relinquishShutdown records an unfreeze already performed by this operation
// and removes the cleanup policy for an original runtime that may still be
// running. Ordinary reconciliation observes a late guest shutdown afterward.
func (s transitionService) relinquishShutdown(ctx context.Context, machine domain.Machine, resumed bool) (domain.Machine, error) {
	return s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.Runtime == nil || current.Runtime.Generation != machine.Runtime.Generation ||
			current.Runtime.Phase != domain.RuntimeCleaning ||
			(current.State != domain.MachineRunning && current.State != domain.MachineFrozen) {
			return nil
		}
		current.Runtime = cloneRuntime(current.Runtime)
		current.Runtime.Phase = domain.RuntimeRunning
		if resumed {
			current.State = domain.MachineRunning
		}
		return nil
	})
}
