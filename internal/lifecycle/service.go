// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"fmt"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/network"
)

var (
	ErrInvalidState             = errors.New("invalid machine state")
	ErrRuntimeStateDisagreement = errors.New("machine runtime and saved state may disagree")
)

type transitionService struct {
	Store   MachineStore
	Backend backend.VM
	Network network.Manager
}

func (s transitionService) executeStart(ctx context.Context, change transitionChange, machine domain.Machine) (domain.Machine, error) {
	var attachment domain.NetworkAttachment
	if change.prepareNetwork {
		var err error
		attachment, err = s.Network.Prepare(ctx, machine)
		if err != nil {
			return domain.Machine{}, err
		}
	}
	runtime, err := s.Backend.Start(ctx, machine, attachment, change.startOptions)
	if err != nil {
		var releaseErr error
		if change.prepareNetwork {
			releaseErr = s.Network.Release(ctx, attachment)
		}
		if releaseErr != nil {
			return domain.Machine{}, runtimeDisagreement(machine.Name, "start", "stopped", "partially started", err, releaseErr)
		}
		return domain.Machine{}, err
	}

	running, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.State != change.target.CurrentState {
			return stateRace("start", current, string(change.target.CurrentState))
		}
		current.Runtime = runtime
		current.State = change.target.ResultState
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
	if err != nil {
		observed, observeErr := s.Store.Resolve(ctx, machine.ID)
		if observeErr == nil && startStateApplied(observed, change, runtime) {
			return observed, nil
		}
		machine.Runtime = runtime
		machine.State = domain.MachineRunning
		stopErr := s.Backend.Stop(ctx, machine)
		var releaseErr error
		if change.prepareNetwork {
			releaseErr = s.Network.Release(ctx, attachment)
		}
		if stopErr == nil && releaseErr == nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine start could not be saved", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "recovery", Value: "the machine was stopped and its network was released"}}, Hint: "retry the operation", Cause: err}
		}
		return domain.Machine{}, runtimeDisagreement(machine.Name, "start", "stopped", "running", err, stopErr, releaseErr)
	}
	return running, nil
}

func startStateApplied(machine domain.Machine, change transitionChange, runtime *domain.Runtime) bool {
	if machine.State != change.target.ResultState || machine.Runtime == nil || runtime == nil {
		return false
	}
	return machine.Runtime.BootID == runtime.BootID && machine.Runtime.QMPPath == runtime.QMPPath
}

func (s transitionService) executeStop(ctx context.Context, change transitionChange, machine domain.Machine) (domain.Machine, error) {
	resumed := false
	if change.resumeBeforeStop {
		if err := s.Backend.Unfreeze(ctx, machine); err != nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine could not be resumed before stopping", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "current state", Value: string(machine.State)}, {Label: "required transition", Value: "frozen to running"}}, Hint: "retry unfreezing the machine before stopping it", Cause: err}
		}
		resumed = true
	}
	if err := s.Backend.Stop(ctx, machine); err != nil {
		if resumed {
			return domain.Machine{}, runtimeDisagreement(machine.Name, "stop", "frozen", "running", err)
		}
		return domain.Machine{}, err
	}
	if change.releaseNetwork && machine.Runtime != nil {
		attachment := runtimeAttachment(machine.Runtime)
		if err := s.Network.Release(ctx, attachment); err != nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine stopped but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}, {Label: "cleanup failure", Value: "machine networking"}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its state", machine.Name), Cause: err}
		}
	}
	updated, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.State != change.target.CurrentState {
			return stateRace("stop", current, string(change.target.CurrentState))
		}
		current.State = change.target.ResultState
		current.Runtime = nil
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
	if err != nil {
		observed, observeErr := s.Store.Resolve(ctx, machine.ID)
		if observeErr == nil && transitionStateApplied(observed, change) {
			return observed, nil
		}
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine stopped but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its state", machine.Name), Cause: err}
	}
	return updated, nil
}

func (s transitionService) executeKill(ctx context.Context, change transitionChange, machine domain.Machine) (domain.Machine, error) {
	if err := s.Backend.Kill(ctx, machine); err != nil {
		return domain.Machine{}, err
	}
	if change.releaseNetwork && machine.Runtime != nil {
		attachment := runtimeAttachment(machine.Runtime)
		if err := s.Network.Release(ctx, attachment); err != nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine stopped but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}, {Label: "cleanup failure", Value: "machine networking"}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its state", machine.Name), Cause: err}
		}
	}
	updated, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.State != change.target.CurrentState {
			return stateRace("force stop", current, string(change.target.CurrentState))
		}
		current.State = change.target.ResultState
		current.Runtime = nil
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
	if err != nil {
		observed, observeErr := s.Store.Resolve(ctx, machine.ID)
		if observeErr == nil && transitionStateApplied(observed, change) {
			return observed, nil
		}
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine stopped but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its state", machine.Name), Cause: err}
	}
	return updated, nil
}

func runtimeAttachment(runtime *domain.Runtime) domain.NetworkAttachment {
	attachment := domain.NetworkAttachment{NamespacePID: runtime.NamespacePID}
	for _, nic := range runtime.NICs {
		attachment.NICs = append(attachment.NICs, domain.NICAttachment{NetworkID: nic.NetworkID, Tap: nic.Tap, NamespacePID: nic.NamespacePID})
	}
	return attachment
}

func (s transitionService) executeFreeze(ctx context.Context, change transitionChange, machine domain.Machine) (domain.Machine, error) {
	if err := s.Backend.Freeze(ctx, machine); err != nil {
		return domain.Machine{}, err
	}
	updated, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.State != change.target.CurrentState {
			return stateRace("freeze", current, string(change.target.CurrentState))
		}
		current.State = change.target.ResultState
		return nil
	})
	if err != nil {
		observed, observeErr := s.Store.Resolve(ctx, machine.ID)
		if observeErr == nil && transitionStateApplied(observed, change) {
			return observed, nil
		}
		return domain.Machine{}, runtimeDisagreement(machine.Name, "freeze", "running", "frozen", err)
	}
	return updated, nil
}

func (s transitionService) executeUnfreeze(ctx context.Context, change transitionChange, machine domain.Machine) (domain.Machine, error) {
	if err := s.Backend.Unfreeze(ctx, machine); err != nil {
		return domain.Machine{}, err
	}
	updated, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.State != change.target.CurrentState {
			return stateRace("unfreeze", current, string(change.target.CurrentState))
		}
		current.State = change.target.ResultState
		return nil
	})
	if err != nil {
		observed, observeErr := s.Store.Resolve(ctx, machine.ID)
		if observeErr == nil && transitionStateApplied(observed, change) {
			return observed, nil
		}
		return domain.Machine{}, runtimeDisagreement(machine.Name, "resume", "frozen", "running", err)
	}
	return updated, nil
}

func transitionStateApplied(machine domain.Machine, change transitionChange) bool {
	if machine.State != change.target.ResultState {
		return false
	}
	if change.target.ResultState == domain.MachineStopped {
		return machine.Runtime == nil
	}
	return machine.Runtime != nil
}

func (s transitionService) execute(ctx context.Context, change transitionChange) (domain.Machine, error) {
	if !validTransition(change) || (change.prepareNetwork || change.releaseNetwork) && s.Network == nil {
		return domain.Machine{}, invalidMachineOperation(change)
	}
	machine, err := s.Store.Resolve(ctx, change.target.MachineID)
	if err != nil {
		return domain.Machine{}, err
	}
	if machine.State != change.target.CurrentState {
		return domain.Machine{}, stateRace(operationLabel(change.operation), &machine, string(change.target.CurrentState))
	}
	switch change.operation {
	case operationStart:
		return s.executeStart(ctx, change, machine)
	case operationStop:
		return s.executeStop(ctx, change, machine)
	case operationKill:
		return s.executeKill(ctx, change, machine)
	case operationFreeze:
		return s.executeFreeze(ctx, change, machine)
	case operationUnfreeze:
		return s.executeUnfreeze(ctx, change, machine)
	default:
		return domain.Machine{}, invalidMachineOperation(change)
	}
}

func validTransition(change transitionChange) bool {
	if change.target.MachineID == "" || !stateAllowed(change.operation, change.target.CurrentState) {
		return false
	}
	switch change.operation {
	case operationStart, operationUnfreeze:
		return change.target.ResultState == domain.MachineRunning
	case operationStop, operationKill:
		return change.target.ResultState == domain.MachineStopped
	case operationFreeze:
		return change.target.ResultState == domain.MachineFrozen
	default:
		return false
	}
}

func invalidMachineOperation(change transitionChange) error {
	fields := []diagnostic.Field{}
	if change.operation != "" {
		fields = append(fields, diagnostic.Field{Label: "operation", Value: string(change.operation)})
	}
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "machine lifecycle operation is unavailable",
		Fields: fields,
	}
}

func runtimeDisagreement(machine, operation, saved, possible string, primary error, related ...error) error {
	related = append(related, ErrRuntimeStateDisagreement)
	return &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine runtime and saved state may disagree", Fields: []diagnostic.Field{{Label: "machine", Value: machine}, {Label: "operation", Value: operation}, {Label: "saved state", Value: saved}, {Label: "possible runtime state", Value: possible}}, Hint: fmt.Sprintf("run 'vm inspect %s' before retrying", machine), Cause: primary, Related: related}
}

func invalid(operation string, machine *domain.Machine, want string) error {
	hint := ""
	summaryOperation := operation
	switch operation {
	case "start":
		summaryOperation = "started"
		if machine.State == domain.MachineFrozen {
			hint = fmt.Sprintf("run 'vm unfreeze %s' instead", machine.Name)
		}
	case "stop":
		summaryOperation = "stopped"
	case "force stop":
		summaryOperation = "force-stopped"
	case "freeze":
		summaryOperation = "frozen"
		hint = fmt.Sprintf("run 'vm start %s' first", machine.Name)
	case "unfreeze":
		summaryOperation = "unfrozen"
	}
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "machine cannot be " + summaryOperation,
		Fields: []diagnostic.Field{
			{Label: "machine", Value: machine.Name},
			{Label: "current state", Value: string(machine.State)},
			{Label: "required state", Value: want},
		},
		Hint: hint, Cause: ErrInvalidState,
	}
}

func stateRace(operation string, machine *domain.Machine, expected string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "machine state changed during " + operation,
		Fields: []diagnostic.Field{
			{Label: "machine", Value: machine.Name},
			{Label: "expected state", Value: expected},
			{Label: "observed state", Value: string(machine.State)},
		},
		Hint: "inspect the machine and retry", Cause: ErrInvalidState,
	}
}
