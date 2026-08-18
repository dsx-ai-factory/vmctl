package lifecycle

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/mutation"
)

var ErrInvalidDestructionPlan = errors.New("invalid machine destruction plan")

type DestructionStore interface {
	Dir() string
	Resolve(context.Context, string) (domain.Machine, error)
	ValidateMachineRemoval(domain.Machine) error
	Remove(context.Context, string) (domain.Machine, error)
}

type DestructionRequest struct {
	Target             string
	Force              bool
	RemovePublications bool
	AllowStackManaged  bool
}

type DestructionTarget struct {
	MachineID   string
	State       domain.MachineState
	Stack       string
	StoragePath string
}

type destructionSnapshot struct {
	MachineID    string
	MachineName  string
	State        domain.MachineState
	Runtime      *domain.Runtime
	Publications []domain.PortPublication
	Stack        string
}

type DestructionPlan struct {
	valid              bool
	operation          Operation
	snapshot           destructionSnapshot
	storagePath        string
	force              bool
	removePublications bool
	allowStackManaged  bool
	steps              []Step
	reconciliation     ReconciliationPolicy
	killPlan           Plan
}

func (p DestructionPlan) Resource() mutation.ResourceRef {
	return mutation.ResourceRef{Kind: mutation.ResourceMachine, ID: p.snapshot.MachineID}
}

func (p DestructionPlan) Operation() Operation { return p.operation }

func (p DestructionPlan) Target() DestructionTarget {
	return DestructionTarget{
		MachineID: p.snapshot.MachineID, State: p.snapshot.State,
		Stack: p.snapshot.Stack, StoragePath: p.storagePath,
	}
}

func (p DestructionPlan) Steps() []Step { return append([]Step(nil), p.steps...) }

func (p DestructionPlan) Reconciliation() ReconciliationPolicy { return p.reconciliation }

func (p DestructionPlan) Force() bool               { return p.force }
func (p DestructionPlan) RemovesPublications() bool { return p.removePublications }
func (p DestructionPlan) AllowsStackManaged() bool  { return p.allowStackManaged }

type destructionService struct {
	Store         DestructionStore
	Transitions   transitionService
	Publications  publicationService
	removeStorage func(string) error
}

func (s destructionService) Plan(ctx context.Context, request DestructionRequest) (DestructionPlan, error) {
	if s.Store == nil {
		return DestructionPlan{}, invalidDestructionPlan("machine store is unavailable")
	}
	machine, err := s.Store.Resolve(ctx, request.Target)
	if err != nil {
		return DestructionPlan{}, err
	}
	if machine.Stack != "" && !request.AllowStackManaged {
		return DestructionPlan{}, managedMachineError(machine)
	}

	planned := machine
	if request.RemovePublications {
		planned.Publications = nil
	}
	if request.Force {
		planned.State = domain.MachineStopped
		planned.Runtime = nil
	}
	if err := s.Store.ValidateMachineRemoval(planned); err != nil {
		return DestructionPlan{}, err
	}
	if request.RemovePublications && len(machine.Publications) != 0 &&
		(machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen) && s.Publications.Runtime == nil {
		return DestructionPlan{}, publicationUnsupported()
	}
	if request.Force && (machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen) && s.Transitions.Backend == nil {
		return DestructionPlan{}, invalidDestructionPlan("machine runtime is unavailable")
	}

	storagePath, err := destructionStoragePath(s.Store.Dir(), machine.ID)
	if err != nil {
		return DestructionPlan{}, err
	}
	plan := DestructionPlan{
		valid: true, operation: OperationDestroy,
		snapshot: snapshotDestructionMachine(machine), storagePath: storagePath,
		force: request.Force, removePublications: request.RemovePublications,
		allowStackManaged: request.AllowStackManaged, reconciliation: ReconciliationNone,
	}
	if request.RemovePublications && len(machine.Publications) != 0 {
		plan.steps = append(plan.steps, StepClearPortPublications)
	}
	if request.Force && (machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen) {
		killPlan, err := s.Transitions.PlanKill(ctx, machine.ID)
		if err != nil {
			return DestructionPlan{}, err
		}
		plan.killPlan = killPlan
		plan.steps = append(plan.steps, killPlan.Steps()...)
	}
	plan.steps = append(plan.steps, StepRemoveMachineRegistration, StepRemoveMachineStorage)
	if plan.hasStep(StepClearPortPublications) || plan.hasStep(StepKillRuntime) {
		plan.reconciliation = ReconciliationInspectRuntime
	}
	return plan, nil
}

func (s destructionService) Apply(ctx context.Context, plan DestructionPlan) (domain.Machine, error) {
	if err := s.validatePlan(plan); err != nil {
		return domain.Machine{}, err
	}
	machine, err := s.Store.Resolve(ctx, plan.snapshot.MachineID)
	if err != nil {
		return domain.Machine{}, err
	}
	if !destructionSnapshotEqual(machine, plan.snapshot) {
		return domain.Machine{}, staleDestructionPlan(plan, "saved lifecycle, ownership, or publication state changed")
	}

	if plan.hasStep(StepClearPortPublications) {
		if _, err := s.Publications.Clear(ctx, machine.ID); err != nil {
			return domain.Machine{}, err
		}
	}
	if plan.hasStep(StepKillRuntime) {
		if _, err := s.Transitions.Apply(ctx, plan.killPlan); err != nil {
			return domain.Machine{}, err
		}
	}
	removed, err := s.Store.Remove(ctx, machine.ID)
	if err != nil {
		return domain.Machine{}, err
	}
	removeStorage := s.removeStorage
	if removeStorage == nil {
		removeStorage = os.RemoveAll
	}
	if err := removeStorage(plan.storagePath); err != nil {
		return domain.Machine{}, deletedMachineStorageError(removed, plan.storagePath, err)
	}
	return removed, nil
}

func (s destructionService) validatePlan(plan DestructionPlan) error {
	if s.Store == nil {
		return invalidDestructionPlan("machine store is unavailable")
	}
	if !plan.valid || plan.operation != OperationDestroy || plan.snapshot.MachineID == "" || plan.snapshot.MachineName == "" {
		return invalidDestructionPlan("machine destruction plan is uninitialized")
	}
	expectedPath, err := destructionStoragePath(s.Store.Dir(), plan.snapshot.MachineID)
	if err != nil {
		return err
	}
	if plan.storagePath != expectedPath {
		return invalidDestructionPlan("machine storage target changed")
	}
	if !plan.hasStep(StepRemoveMachineRegistration) || !plan.hasStep(StepRemoveMachineStorage) {
		return invalidDestructionPlan("machine destruction effects are incomplete")
	}
	if plan.hasStep(StepClearPortPublications) && !plan.removePublications {
		return invalidDestructionPlan("publication cleanup was not authorized")
	}
	if plan.hasStep(StepKillRuntime) && !plan.force {
		return invalidDestructionPlan("forced runtime termination was not authorized")
	}
	if plan.hasStep(StepKillRuntime) && (!validPlan(plan.killPlan) || plan.killPlan.target.MachineID != plan.snapshot.MachineID || plan.killPlan.target.CurrentState != plan.snapshot.State) {
		return invalidDestructionPlan("forced runtime termination plan does not match the machine snapshot")
	}
	if plan.snapshot.Stack != "" && !plan.allowStackManaged {
		return invalidDestructionPlan("managed machine removal was not authorized")
	}
	return nil
}

func (p DestructionPlan) hasStep(want Step) bool {
	for _, step := range p.steps {
		if step == want {
			return true
		}
	}
	return false
}

func snapshotDestructionMachine(machine domain.Machine) destructionSnapshot {
	return destructionSnapshot{
		MachineID: machine.ID, MachineName: machine.Name, State: machine.State,
		Runtime:      cloneRuntime(machine.Runtime),
		Publications: append([]domain.PortPublication(nil), machine.Publications...),
		Stack:        machine.Stack,
	}
}

func destructionSnapshotEqual(machine domain.Machine, snapshot destructionSnapshot) bool {
	return machine.ID == snapshot.MachineID && machine.Name == snapshot.MachineName &&
		machine.State == snapshot.State && machine.Stack == snapshot.Stack &&
		reflect.DeepEqual(machine.Runtime, snapshot.Runtime) &&
		reflect.DeepEqual(machine.Publications, snapshot.Publications)
}

func destructionStoragePath(stateDir, machineID string) (string, error) {
	stateDir = filepath.Clean(strings.TrimSpace(stateDir))
	if stateDir == "." || !filepath.IsAbs(stateDir) {
		return "", invalidDestructionPlan("state directory is unavailable")
	}
	if machineID == "" || filepath.Base(machineID) != machineID || machineID == "." {
		return "", invalidDestructionPlan("machine storage identity is unsafe")
	}
	return filepath.Join(stateDir, "machines", machineID), nil
}

func cloneRuntime(runtime *domain.Runtime) *domain.Runtime {
	if runtime == nil {
		return nil
	}
	copied := *runtime
	copied.NICs = append([]domain.RuntimeNIC(nil), runtime.NICs...)
	return &copied
}

func managedMachineError(machine domain.Machine) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "machine is managed by a stack",
		Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "stack", Value: machine.Stack}},
		Hint:   "use 'vm stack down -f <path>' with the owning stack file",
	}
}

func invalidDestructionPlan(problem string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "machine destruction plan is invalid",
		Fields: []diagnostic.Field{{Label: "problem", Value: problem}},
		Hint:   "create a new machine destruction plan before applying it", Cause: ErrInvalidDestructionPlan,
	}
}

func staleDestructionPlan(plan DestructionPlan, change string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "machine changed after destruction planning",
		Fields: []diagnostic.Field{{Label: "machine", Value: plan.snapshot.MachineName}, {Label: "change", Value: change}},
		Hint:   "inspect the machine and retry destruction", Cause: ErrInvalidDestructionPlan,
	}
}

func deletedMachineStorageError(machine domain.Machine, path string, cause error) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: "machine was deleted but its storage could not be removed",
		Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "orphaned path", Value: path}},
		Hint:   "inspect and remove the orphaned directory manually", Cause: cause,
	}
}
