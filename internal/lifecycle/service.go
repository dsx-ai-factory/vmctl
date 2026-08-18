package lifecycle

import (
	"context"
	"errors"
	"fmt"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/network"
)

var (
	ErrInvalidPlan              = errors.New("invalid lifecycle plan")
	ErrInvalidState             = errors.New("invalid machine state")
	ErrRuntimeStateDisagreement = errors.New("machine runtime and saved state may disagree")
)

type transitionService struct {
	Store   MachineStore
	Backend backend.VM
	Network network.Manager
}

func (s transitionService) Start(ctx context.Context, target string, options ...backend.StartOptions) (domain.Machine, error) {
	plan, err := s.PlanStart(target, options...)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

func (s transitionService) applyStart(ctx context.Context, plan Plan, machine domain.Machine) (domain.Machine, error) {
	var attachment domain.NetworkAttachment
	if plan.hasStep(StepPrepareNetwork) {
		var err error
		attachment, err = s.Network.Prepare(ctx, machine)
		if err != nil {
			return domain.Machine{}, err
		}
	}
	runtime, err := s.Backend.Start(ctx, machine, attachment, plan.startOptions)
	if err != nil {
		var releaseErr error
		if plan.hasStep(StepPrepareNetwork) {
			releaseErr = s.Network.Release(ctx, attachment)
		}
		if releaseErr != nil {
			return domain.Machine{}, runtimeDisagreement(machine.Name, "start", "stopped", "partially started", err, releaseErr)
		}
		return domain.Machine{}, err
	}

	running, err := s.Store.Update(machine.ID, func(current *domain.Machine) error {
		if current.State != plan.target.CurrentState {
			return stateRace("start", current, string(plan.target.CurrentState))
		}
		current.Runtime = runtime
		current.State = plan.target.ResultState
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
	if err != nil {
		machine.Runtime = runtime
		machine.State = domain.MachineRunning
		stopErr := s.Backend.Stop(ctx, machine)
		var releaseErr error
		if plan.hasStep(StepPrepareNetwork) {
			releaseErr = s.Network.Release(ctx, attachment)
		}
		if stopErr == nil && releaseErr == nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine start could not be saved", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "recovery", Value: "the machine was stopped and its network was released"}}, Hint: "retry the operation", Cause: err}
		}
		return domain.Machine{}, runtimeDisagreement(machine.Name, "start", "stopped", "running", err, stopErr, releaseErr)
	}
	return running, nil
}

func (s transitionService) Stop(ctx context.Context, target string) (domain.Machine, error) {
	plan, err := s.PlanStop(target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

func (s transitionService) applyStop(ctx context.Context, plan Plan, machine domain.Machine) (domain.Machine, error) {
	resumed := false
	if plan.hasStep(StepResumeRuntime) {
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
	if plan.hasStep(StepReleaseNetwork) && machine.Runtime != nil {
		attachment := runtimeAttachment(machine.Runtime)
		if err := s.Network.Release(ctx, attachment); err != nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine stopped but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}, {Label: "cleanup failure", Value: "machine networking"}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its state", machine.Name), Cause: err}
		}
	}
	updated, err := s.Store.Update(machine.ID, func(current *domain.Machine) error {
		if current.State != plan.target.CurrentState {
			return stateRace("stop", current, string(plan.target.CurrentState))
		}
		current.State = plan.target.ResultState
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

func (s transitionService) Kill(ctx context.Context, target string) (domain.Machine, error) {
	plan, err := s.PlanKill(target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

func (s transitionService) applyKill(ctx context.Context, plan Plan, machine domain.Machine) (domain.Machine, error) {
	if err := s.Backend.Kill(ctx, machine); err != nil {
		return domain.Machine{}, err
	}
	if plan.hasStep(StepReleaseNetwork) && machine.Runtime != nil {
		attachment := runtimeAttachment(machine.Runtime)
		if err := s.Network.Release(ctx, attachment); err != nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine stopped but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}, {Label: "cleanup failure", Value: "machine networking"}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its state", machine.Name), Cause: err}
		}
	}
	updated, err := s.Store.Update(machine.ID, func(current *domain.Machine) error {
		if current.State != plan.target.CurrentState {
			return stateRace("force stop", current, string(plan.target.CurrentState))
		}
		current.State = plan.target.ResultState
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

func (s transitionService) Freeze(ctx context.Context, target string) (domain.Machine, error) {
	plan, err := s.PlanFreeze(target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

func (s transitionService) applyFreeze(ctx context.Context, plan Plan, machine domain.Machine) (domain.Machine, error) {
	if err := s.Backend.Freeze(ctx, machine); err != nil {
		return domain.Machine{}, err
	}
	updated, err := s.Store.Update(machine.ID, func(current *domain.Machine) error {
		if current.State != plan.target.CurrentState {
			return stateRace("freeze", current, string(plan.target.CurrentState))
		}
		current.State = plan.target.ResultState
		return nil
	})
	if err != nil {
		return domain.Machine{}, runtimeDisagreement(machine.Name, "freeze", "running", "frozen", err)
	}
	return updated, nil
}

func (s transitionService) Unfreeze(ctx context.Context, target string) (domain.Machine, error) {
	plan, err := s.PlanUnfreeze(target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

func (s transitionService) applyUnfreeze(ctx context.Context, plan Plan, machine domain.Machine) (domain.Machine, error) {
	if err := s.Backend.Unfreeze(ctx, machine); err != nil {
		return domain.Machine{}, err
	}
	updated, err := s.Store.Update(machine.ID, func(current *domain.Machine) error {
		if current.State != plan.target.CurrentState {
			return stateRace("unfreeze", current, string(plan.target.CurrentState))
		}
		current.State = plan.target.ResultState
		return nil
	})
	if err != nil {
		return domain.Machine{}, runtimeDisagreement(machine.Name, "resume", "frozen", "running", err)
	}
	return updated, nil
}

func (s transitionService) Apply(ctx context.Context, plan Plan) (domain.Machine, error) {
	if !validPlan(plan) || (plan.hasStep(StepPrepareNetwork) || plan.hasStep(StepReleaseNetwork)) && s.Network == nil {
		return domain.Machine{}, invalidPlan(plan)
	}
	machine, err := s.Store.Resolve(plan.target.MachineID)
	if err != nil {
		return domain.Machine{}, err
	}
	if machine.State != plan.target.CurrentState {
		return domain.Machine{}, stateRace(operationLabel(plan.operation), &machine, string(plan.target.CurrentState))
	}
	switch plan.operation {
	case OperationStart:
		return s.applyStart(ctx, plan, machine)
	case OperationStop:
		return s.applyStop(ctx, plan, machine)
	case OperationKill:
		return s.applyKill(ctx, plan, machine)
	case OperationFreeze:
		return s.applyFreeze(ctx, plan, machine)
	case OperationUnfreeze:
		return s.applyUnfreeze(ctx, plan, machine)
	default:
		return domain.Machine{}, invalidPlan(plan)
	}
}

func validPlan(plan Plan) bool {
	if !plan.valid || plan.target.MachineID == "" || !stateAllowed(plan.operation, plan.target.CurrentState) {
		return false
	}
	switch plan.operation {
	case OperationStart, OperationUnfreeze:
		return plan.target.ResultState == domain.MachineRunning
	case OperationStop, OperationKill:
		return plan.target.ResultState == domain.MachineStopped
	case OperationFreeze:
		return plan.target.ResultState == domain.MachineFrozen
	default:
		return false
	}
}

func invalidPlan(plan Plan) error {
	fields := []diagnostic.Field{}
	if plan.operation != "" {
		fields = append(fields, diagnostic.Field{Label: "operation", Value: string(plan.operation)})
	}
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "machine lifecycle plan is invalid",
		Fields: fields, Hint: "create a new lifecycle plan before applying it", Cause: ErrInvalidPlan,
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
