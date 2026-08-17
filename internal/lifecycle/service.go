package lifecycle

import (
	"context"
	"errors"
	"fmt"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/network"
	"github.com/awrenn/vm/internal/state"
)

var ErrInvalidState = errors.New("invalid machine state")

type Service struct {
	Store   *state.Store
	Backend backend.VM
	Network network.Manager
}

func (s Service) Start(ctx context.Context, target string, options ...backend.StartOptions) (domain.Machine, error) {
	machine, err := s.Store.Resolve(target)
	if err != nil {
		return domain.Machine{}, err
	}
	if machine.State != domain.MachineStopped {
		return domain.Machine{}, invalid("start", &machine, "stopped")
	}
	if err := s.Store.VerifyMachineImage(machine); err != nil {
		return domain.Machine{}, err
	}

	var attachment domain.NetworkAttachment
	if s.Network != nil {
		attachment, err = s.Network.Prepare(ctx, machine)
		if err != nil {
			return domain.Machine{}, err
		}
	}
	var startOptions backend.StartOptions
	if len(options) > 0 {
		startOptions = options[0]
	}
	runtime, err := s.Backend.Start(ctx, machine, attachment, startOptions)
	if err != nil {
		if s.Network != nil {
			_ = s.Network.Release(ctx, attachment)
		}
		return domain.Machine{}, err
	}

	running, err := s.Store.Update(machine.ID, func(current *domain.Machine) error {
		if current.State != domain.MachineStopped {
			return stateRace("start", current, "stopped")
		}
		current.Runtime = runtime
		current.State = domain.MachineRunning
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
	if err != nil {
		machine.Runtime = runtime
		machine.State = domain.MachineRunning
		stopErr := s.Backend.Stop(ctx, machine)
		var releaseErr error
		if s.Network != nil {
			releaseErr = s.Network.Release(ctx, attachment)
		}
		if stopErr == nil && releaseErr == nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine start could not be saved", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "recovery", Value: "the machine was stopped and its network was released"}}, Hint: "retry the operation", Cause: err}
		}
		return domain.Machine{}, runtimeDisagreement(machine.Name, "start", "stopped", "running", err, stopErr, releaseErr)
	}
	return running, nil
}

func (s Service) Stop(ctx context.Context, target string) (domain.Machine, error) {
	machine, err := s.Store.Resolve(target)
	if err != nil {
		return domain.Machine{}, err
	}
	if machine.State != domain.MachineRunning && machine.State != domain.MachineFrozen {
		return domain.Machine{}, invalid("stop", &machine, "running or frozen")
	}
	if machine.State == domain.MachineFrozen {
		if err := s.Backend.Unfreeze(ctx, machine); err != nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine could not be resumed before stopping", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "current state", Value: string(machine.State)}, {Label: "required transition", Value: "frozen to running"}}, Hint: "retry unfreezing the machine before stopping it", Cause: err}
		}
	}
	if err := s.Backend.Stop(ctx, machine); err != nil {
		return domain.Machine{}, err
	}
	if s.Network != nil && machine.Runtime != nil {
		attachment := runtimeAttachment(machine.Runtime)
		if err := s.Network.Release(ctx, attachment); err != nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine stopped but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}, {Label: "cleanup failure", Value: "machine networking"}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its state", machine.Name), Cause: err}
		}
	}
	updated, err := s.Store.Update(machine.ID, func(current *domain.Machine) error {
		if current.State != domain.MachineRunning && current.State != domain.MachineFrozen {
			return stateRace("stop", current, "running or frozen")
		}
		current.State = domain.MachineStopped
		current.Runtime = nil
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
	if err != nil {
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine stopped but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its state", machine.Name), Cause: err}
	}
	return updated, nil
}

func (s Service) Kill(ctx context.Context, target string) (domain.Machine, error) {
	machine, err := s.Store.Resolve(target)
	if err != nil {
		return domain.Machine{}, err
	}
	if machine.State != domain.MachineRunning && machine.State != domain.MachineFrozen {
		return domain.Machine{}, invalid("force stop", &machine, "running or frozen")
	}
	if err := s.Backend.Kill(ctx, machine); err != nil {
		return domain.Machine{}, err
	}
	if s.Network != nil && machine.Runtime != nil {
		attachment := runtimeAttachment(machine.Runtime)
		if err := s.Network.Release(ctx, attachment); err != nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine stopped but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}, {Label: "cleanup failure", Value: "machine networking"}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its state", machine.Name), Cause: err}
		}
	}
	updated, err := s.Store.Update(machine.ID, func(current *domain.Machine) error {
		if current.State != domain.MachineRunning && current.State != domain.MachineFrozen {
			return stateRace("force stop", current, "running or frozen")
		}
		current.State = domain.MachineStopped
		current.Runtime = nil
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
	if err != nil {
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

func (s Service) Freeze(ctx context.Context, target string) (domain.Machine, error) {
	changed := false
	machineName := target
	machine, err := s.Store.Update(target, func(machine *domain.Machine) error {
		machineName = machine.Name
		if machine.State != domain.MachineRunning {
			return invalid("freeze", machine, "running")
		}
		if err := s.Backend.Freeze(ctx, *machine); err != nil {
			return err
		}
		changed = true
		machine.State = domain.MachineFrozen
		return nil
	})
	if err != nil && changed {
		return domain.Machine{}, runtimeDisagreement(machineName, "freeze", "running", "frozen", err)
	}
	return machine, err
}

func (s Service) Unfreeze(ctx context.Context, target string) (domain.Machine, error) {
	changed := false
	machineName := target
	machine, err := s.Store.Update(target, func(machine *domain.Machine) error {
		machineName = machine.Name
		if machine.State != domain.MachineFrozen {
			return invalid("unfreeze", machine, "frozen")
		}
		if err := s.Backend.Unfreeze(ctx, *machine); err != nil {
			return err
		}
		changed = true
		machine.State = domain.MachineRunning
		return nil
	})
	if err != nil && changed {
		return domain.Machine{}, runtimeDisagreement(machineName, "resume", "frozen", "running", err)
	}
	return machine, err
}

func runtimeDisagreement(machine, operation, saved, possible string, primary error, related ...error) error {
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
