package lifecycle

import (
	"context"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/mutation"
)

type MachineStore interface {
	Resolve(context.Context, string) (domain.Machine, error)
	VerifyMachineImage(context.Context, domain.Machine) error
	Update(context.Context, string, func(*domain.Machine) error) (domain.Machine, error)
}

type Operation = mutation.Operation

const (
	OperationCreate    Operation = "create"
	OperationClone     Operation = "clone"
	OperationRun       Operation = "run"
	OperationStart     Operation = "start"
	OperationStop      Operation = "stop"
	OperationKill      Operation = "kill"
	OperationFreeze    Operation = "freeze"
	OperationUnfreeze  Operation = "unfreeze"
	OperationPublish   Operation = "publish"
	OperationUnpublish Operation = "unpublish"
	OperationDestroy   Operation = "destroy"
)

type Prerequisite string

const (
	PrerequisiteMachineConfigurationValid Prerequisite = "machine-configuration-valid"
	PrerequisiteCatalogConflictsAbsent    Prerequisite = "catalog-conflicts-absent"
	PrerequisiteImageResolved             Prerequisite = "image-resolved"
	PrerequisiteMachineState              Prerequisite = "machine-state"
	PrerequisiteBackingImageHealthy       Prerequisite = "backing-image-healthy"
)

type Step = mutation.Step

const (
	StepPrepareMachineDisk        Step = "prepare-machine-disk"
	StepCopyMachineDisk           Step = "copy-machine-disk"
	StepPrepareConfigDrive        Step = "prepare-config-drive"
	StepRegisterMachine           Step = "register-machine"
	StepRemoveMachineRegistration Step = "remove-machine-registration"
	StepRemoveMachineStorage      Step = "remove-machine-storage"
	StepPrepareNetwork            Step = "prepare-network"
	StepStartRuntime              Step = "start-runtime"
	StepResumeRuntime             Step = "resume-runtime"
	StepStopRuntime               Step = "stop-runtime"
	StepKillRuntime               Step = "kill-runtime"
	StepFreezeRuntime             Step = "freeze-runtime"
	StepReleaseNetwork            Step = "release-network"
	StepSaveRunningState          Step = "save-running-state"
	StepSaveFrozenState           Step = "save-frozen-state"
	StepSaveStoppedState          Step = "save-stopped-state"
	StepPublishPortRuntime        Step = "publish-port-runtime"
	StepUnpublishPortRuntime      Step = "unpublish-port-runtime"
	StepSavePortPublication       Step = "save-port-publication"
	StepRemovePortPublication     Step = "remove-port-publication"
	StepClearPortPublications     Step = "clear-port-publications"
)

type ReconciliationPolicy = mutation.ReconciliationPolicy

const (
	ReconciliationNone           ReconciliationPolicy = "none"
	ReconciliationInspectRuntime ReconciliationPolicy = "inspect-machine-runtime"
)

type Target struct {
	MachineID    string
	CurrentState domain.MachineState
	ResultState  domain.MachineState
}

type Compensation struct {
	FailureStep Step
	Steps       []Step
}

type Plan struct {
	valid          bool
	operation      Operation
	target         Target
	prerequisites  []Prerequisite
	steps          []Step
	compensations  []Compensation
	reconciliation ReconciliationPolicy
	startOptions   backend.StartOptions
}

func (p Plan) Operation() Operation { return p.operation }
func (p Plan) Target() Target       { return p.target }

func (p Plan) Resource() mutation.ResourceRef {
	return mutation.ResourceRef{Kind: mutation.ResourceMachine, ID: p.target.MachineID}
}

func (p Plan) Prerequisites() []Prerequisite {
	return append([]Prerequisite(nil), p.prerequisites...)
}

func (p Plan) Steps() []Step {
	return append([]Step(nil), p.steps...)
}

func (p Plan) Compensations() []Compensation {
	result := make([]Compensation, len(p.compensations))
	for index, compensation := range p.compensations {
		result[index] = compensation
		result[index].Steps = append([]Step(nil), compensation.Steps...)
	}
	return result
}

func (p Plan) Reconciliation() ReconciliationPolicy { return p.reconciliation }
func (p Plan) StartOptions() backend.StartOptions   { return p.startOptions }

func (p Plan) hasStep(want Step) bool {
	for _, step := range p.steps {
		if step == want {
			return true
		}
	}
	return false
}

func (s transitionService) PlanStart(ctx context.Context, target string, options ...backend.StartOptions) (Plan, error) {
	machine, err := s.resolveForPlan(ctx, target, OperationStart)
	if err != nil {
		return Plan{}, err
	}
	if err := s.Store.VerifyMachineImage(ctx, machine); err != nil {
		return Plan{}, err
	}
	return s.planStart(machine, options...), nil
}

func (s transitionService) planStart(machine domain.Machine, options ...backend.StartOptions) Plan {
	plan := newPlan(OperationStart, machine, domain.MachineRunning)
	plan.prerequisites = append(plan.prerequisites, PrerequisiteBackingImageHealthy)
	if len(options) != 0 {
		plan.startOptions = options[0]
	}
	if s.Network != nil {
		plan.steps = append(plan.steps, StepPrepareNetwork)
	}
	plan.steps = append(plan.steps, StepStartRuntime, StepSaveRunningState)
	if s.Network != nil {
		plan.compensations = append(plan.compensations,
			Compensation{FailureStep: StepStartRuntime, Steps: []Step{StepReleaseNetwork}},
			Compensation{FailureStep: StepSaveRunningState, Steps: []Step{StepStopRuntime, StepReleaseNetwork}},
		)
	} else {
		plan.compensations = append(plan.compensations,
			Compensation{FailureStep: StepSaveRunningState, Steps: []Step{StepStopRuntime}},
		)
	}
	return plan
}

func (s transitionService) PlanStop(ctx context.Context, target string) (Plan, error) {
	machine, err := s.resolveForPlan(ctx, target, OperationStop)
	if err != nil {
		return Plan{}, err
	}
	plan := newPlan(OperationStop, machine, domain.MachineStopped)
	if machine.State == domain.MachineFrozen {
		plan.steps = append(plan.steps, StepResumeRuntime)
	}
	plan.steps = append(plan.steps, StepStopRuntime)
	if s.Network != nil {
		plan.steps = append(plan.steps, StepReleaseNetwork)
	}
	plan.steps = append(plan.steps, StepSaveStoppedState)
	return plan, nil
}

func (s transitionService) PlanKill(ctx context.Context, target string) (Plan, error) {
	machine, err := s.resolveForPlan(ctx, target, OperationKill)
	if err != nil {
		return Plan{}, err
	}
	plan := newPlan(OperationKill, machine, domain.MachineStopped)
	plan.steps = append(plan.steps, StepKillRuntime)
	if s.Network != nil {
		plan.steps = append(plan.steps, StepReleaseNetwork)
	}
	plan.steps = append(plan.steps, StepSaveStoppedState)
	return plan, nil
}

func (s transitionService) PlanFreeze(ctx context.Context, target string) (Plan, error) {
	machine, err := s.resolveForPlan(ctx, target, OperationFreeze)
	if err != nil {
		return Plan{}, err
	}
	plan := newPlan(OperationFreeze, machine, domain.MachineFrozen)
	plan.steps = append(plan.steps, StepFreezeRuntime, StepSaveFrozenState)
	return plan, nil
}

func (s transitionService) PlanUnfreeze(ctx context.Context, target string) (Plan, error) {
	machine, err := s.resolveForPlan(ctx, target, OperationUnfreeze)
	if err != nil {
		return Plan{}, err
	}
	plan := newPlan(OperationUnfreeze, machine, domain.MachineRunning)
	plan.steps = append(plan.steps, StepResumeRuntime, StepSaveRunningState)
	return plan, nil
}

func newPlan(operation Operation, machine domain.Machine, result domain.MachineState) Plan {
	return Plan{
		valid:          true,
		operation:      operation,
		target:         Target{MachineID: machine.ID, CurrentState: machine.State, ResultState: result},
		prerequisites:  []Prerequisite{PrerequisiteMachineState},
		reconciliation: ReconciliationInspectRuntime,
	}
}

func (s transitionService) resolveForPlan(ctx context.Context, target string, operation Operation) (domain.Machine, error) {
	machine, err := s.Store.Resolve(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	want := requiredState(operation)
	if !stateAllowed(operation, machine.State) {
		return domain.Machine{}, invalid(operationLabel(operation), &machine, want)
	}
	return machine, nil
}

func stateAllowed(operation Operation, current domain.MachineState) bool {
	switch operation {
	case OperationStart:
		return current == domain.MachineStopped
	case OperationStop, OperationKill:
		return current == domain.MachineRunning || current == domain.MachineFrozen
	case OperationFreeze:
		return current == domain.MachineRunning
	case OperationUnfreeze:
		return current == domain.MachineFrozen
	default:
		return false
	}
}

func requiredState(operation Operation) string {
	switch operation {
	case OperationStart:
		return "stopped"
	case OperationStop, OperationKill:
		return "running or frozen"
	case OperationFreeze:
		return "running"
	case OperationUnfreeze:
		return "frozen"
	default:
		return "known"
	}
}

func operationLabel(operation Operation) string {
	if operation == OperationKill {
		return "force stop"
	}
	return string(operation)
}
