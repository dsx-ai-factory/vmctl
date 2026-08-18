package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/mutation"
)

var ErrInvalidPublicationPlan = errors.New("invalid port publication plan")

type PublicationTarget struct {
	MachineID   string
	State       domain.MachineState
	Publication domain.PortPublication
}

type PublicationPlan struct {
	valid          bool
	operation      Operation
	snapshot       publicationSnapshot
	publication    domain.PortPublication
	steps          []Step
	compensations  []Compensation
	reconciliation ReconciliationPolicy
}

func (p PublicationPlan) Resource() mutation.ResourceRef {
	return mutation.ResourceRef{Kind: mutation.ResourceMachine, ID: p.snapshot.MachineID}
}

func (p PublicationPlan) Operation() Operation { return p.operation }

func (p PublicationPlan) Target() PublicationTarget {
	return PublicationTarget{MachineID: p.snapshot.MachineID, State: p.snapshot.State, Publication: p.publication}
}

func (p PublicationPlan) Steps() []Step { return append([]Step(nil), p.steps...) }

func (p PublicationPlan) Compensations() []Compensation {
	result := make([]Compensation, len(p.compensations))
	for index, compensation := range p.compensations {
		result[index] = compensation
		result[index].Steps = append([]Step(nil), compensation.Steps...)
	}
	return result
}

func (p PublicationPlan) Reconciliation() ReconciliationPolicy { return p.reconciliation }

type PublicationResult struct {
	Machine     domain.Machine
	Publication domain.PortPublication
}

type publicationSnapshot struct {
	MachineID    string
	MachineName  string
	State        domain.MachineState
	AllowEgress  bool
	Runtime      *domain.Runtime
	Publications []domain.PortPublication
}

type PublicationStore interface {
	Resolve(context.Context, string) (domain.Machine, error)
	List(context.Context) ([]domain.Machine, error)
	Update(context.Context, string, func(*domain.Machine) error) (domain.Machine, error)
}

type publicationService struct {
	Store   PublicationStore
	Runtime backend.PortPublisher
}

func (s publicationService) PlanPublish(ctx context.Context, target string, publication domain.PortPublication) (PublicationPlan, error) {
	if s.Store == nil {
		return PublicationPlan{}, invalidPublicationPlan("machine store is unavailable")
	}
	machine, err := s.Store.Resolve(ctx, target)
	if err != nil {
		return PublicationPlan{}, err
	}
	if machine.State != domain.MachineRunning {
		return PublicationPlan{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "port cannot be published for a stopped machine",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "current state", Value: string(machine.State)}, {Label: "required state", Value: "running"}},
			Hint:   fmt.Sprintf("start the machine with 'vm start %s' and retry", machine.Name),
		}
	}
	if !machine.AllowEgress {
		return PublicationPlan{}, &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "port publishing requires an egress NIC",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
			Hint:   "add '--allow-egress' when creating or running the machine",
		}
	}
	for _, existing := range machine.Publications {
		if sameHostPort(existing, publication) {
			return PublicationPlan{}, &diagnostic.Error{
				Code: diagnostic.CodeConflict, Summary: "host port is already published",
				Fields: []diagnostic.Field{{Label: "host endpoint", Value: endpoint(existing)}, {Label: "existing machine", Value: machine.Name}, {Label: "existing guest port", Value: strconv.Itoa(existing.GuestPort)}},
				Hint:   "choose another host port or remove the existing publication",
			}
		}
	}
	if s.Runtime == nil {
		return PublicationPlan{}, publicationUnsupported()
	}
	return PublicationPlan{
		valid: true, operation: OperationPublish, snapshot: snapshotPublicationMachine(machine), publication: publication,
		steps:          []Step{StepPublishPortRuntime, StepSavePortPublication},
		compensations:  []Compensation{{FailureStep: StepSavePortPublication, Steps: []Step{StepUnpublishPortRuntime}}},
		reconciliation: ReconciliationInspectRuntime,
	}, nil
}

func (s publicationService) PlanUnpublish(ctx context.Context, hostPort int) (PublicationPlan, error) {
	if s.Store == nil {
		return PublicationPlan{}, invalidPublicationPlan("machine store is unavailable")
	}
	machines, err := s.Store.List(ctx)
	if err != nil {
		return PublicationPlan{}, err
	}
	for _, machine := range machines {
		for _, publication := range machine.Publications {
			if publication.Protocol == "tcp" && publication.HostPort == hostPort {
				return s.planUnpublish(machine, publication)
			}
		}
	}
	return PublicationPlan{}, publicationNotFound(hostPort)
}

func (s publicationService) planUnpublish(machine domain.Machine, publication domain.PortPublication) (PublicationPlan, error) {
	steps := []Step{}
	reconciliation := ReconciliationNone
	if machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen {
		if s.Runtime == nil {
			return PublicationPlan{}, publicationUnsupported()
		}
		steps = append(steps, StepUnpublishPortRuntime)
		reconciliation = ReconciliationInspectRuntime
	}
	steps = append(steps, StepRemovePortPublication)
	return PublicationPlan{
		valid: true, operation: OperationUnpublish, snapshot: snapshotPublicationMachine(machine), publication: publication,
		steps: steps, reconciliation: reconciliation,
	}, nil
}

func (s publicationService) Apply(ctx context.Context, plan PublicationPlan) (PublicationResult, error) {
	if err := s.validatePlan(plan); err != nil {
		return PublicationResult{}, err
	}
	machine, err := s.Store.Resolve(ctx, plan.snapshot.MachineID)
	if err != nil {
		return PublicationResult{}, err
	}
	if !publicationSnapshotEqual(machine, plan.snapshot) {
		return PublicationResult{}, stalePublicationPlan(plan, "saved machine state or publications changed")
	}

	switch plan.operation {
	case OperationPublish:
		return s.applyPublish(ctx, plan, machine)
	case OperationUnpublish:
		return s.applyUnpublish(ctx, plan, machine)
	default:
		return PublicationResult{}, invalidPublicationPlan("port publication operation is unknown")
	}
}

func (s publicationService) applyPublish(ctx context.Context, plan PublicationPlan, machine domain.Machine) (PublicationResult, error) {
	runtime := s.Runtime
	if err := runtime.Publish(ctx, machine, plan.publication); err != nil {
		return PublicationResult{}, err
	}
	updated, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		current.Publications = append(current.Publications, plan.publication)
		return nil
	})
	if err == nil {
		return PublicationResult{Machine: updated, Publication: plan.publication}, nil
	}
	rollbackErr := runtime.Unpublish(ctx, machine, plan.publication)
	if rollbackErr == nil {
		return PublicationResult{}, &diagnostic.Error{
			Code: diagnostic.CodeInternal, Summary: "port publication could not be saved",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "host endpoint", Value: endpoint(plan.publication)}, {Label: "recovery", Value: "the runtime change was rolled back"}},
			Hint:   "retry the operation", Cause: err,
		}
	}
	return PublicationResult{}, publicationStateDisagreement(machine, plan.publication, "publish port", "port is not published", "port is published", err, rollbackErr)
}

func (s publicationService) applyUnpublish(ctx context.Context, plan PublicationPlan, machine domain.Machine) (PublicationResult, error) {
	runtimeRemoved := false
	if plan.hasStep(StepUnpublishPortRuntime) {
		runtime := s.Runtime
		if err := runtime.Unpublish(ctx, machine, plan.publication); err != nil {
			return PublicationResult{}, err
		}
		runtimeRemoved = true
	}
	updated, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		kept := current.Publications[:0]
		for _, candidate := range current.Publications {
			if !sameHostPort(candidate, plan.publication) {
				kept = append(kept, candidate)
			}
		}
		current.Publications = kept
		return nil
	})
	if err != nil && runtimeRemoved {
		return PublicationResult{}, publicationStateDisagreement(machine, plan.publication, "remove port publication", "port is published", "port is not published", err)
	}
	if err != nil {
		return PublicationResult{}, err
	}
	return PublicationResult{Machine: updated, Publication: plan.publication}, nil
}

func (s publicationService) List(ctx context.Context, target string) ([]PublicationResult, error) {
	if s.Store == nil {
		return nil, invalidPublicationPlan("machine store is unavailable")
	}
	var machines []domain.Machine
	if target == "" {
		listed, err := s.Store.List(ctx)
		if err != nil {
			return nil, err
		}
		machines = listed
	} else {
		machine, err := s.Store.Resolve(ctx, target)
		if err != nil {
			return nil, err
		}
		machines = []domain.Machine{machine}
	}
	var result []PublicationResult
	for _, machine := range machines {
		for _, publication := range machine.Publications {
			result = append(result, PublicationResult{Machine: machine, Publication: publication})
		}
	}
	return result, nil
}

func (s publicationService) Clear(ctx context.Context, target string) (domain.Machine, error) {
	if s.Store == nil {
		return domain.Machine{}, invalidPublicationPlan("machine store is unavailable")
	}
	for {
		machine, err := s.Store.Resolve(ctx, target)
		if err != nil {
			return domain.Machine{}, err
		}
		if len(machine.Publications) == 0 {
			return machine, nil
		}
		plan, err := s.planUnpublish(machine, machine.Publications[0])
		if err != nil {
			return domain.Machine{}, err
		}
		if _, err := s.Apply(ctx, plan); err != nil {
			return domain.Machine{}, err
		}
	}
}

func (s publicationService) validatePlan(plan PublicationPlan) error {
	if s.Store == nil {
		return invalidPublicationPlan("machine store is unavailable")
	}
	if !plan.valid || plan.snapshot.MachineID == "" || plan.publication.Protocol == "" {
		return invalidPublicationPlan("port publication plan is uninitialized")
	}
	switch plan.operation {
	case OperationPublish:
		if plan.snapshot.State != domain.MachineRunning || !plan.hasStep(StepPublishPortRuntime) || !plan.hasStep(StepSavePortPublication) {
			return invalidPublicationPlan("publish plan does not describe a running machine mutation")
		}
		if s.Runtime == nil {
			return invalidPublicationPlan("port publication runtime is unavailable")
		}
	case OperationUnpublish:
		if !plan.hasStep(StepRemovePortPublication) {
			return invalidPublicationPlan("unpublish plan does not remove saved state")
		}
		if plan.hasStep(StepUnpublishPortRuntime) {
			if s.Runtime == nil {
				return invalidPublicationPlan("port publication runtime is unavailable")
			}
		}
	default:
		return invalidPublicationPlan("port publication operation is unknown")
	}
	return nil
}

func (p PublicationPlan) hasStep(want Step) bool {
	for _, step := range p.steps {
		if step == want {
			return true
		}
	}
	return false
}

func snapshotPublicationMachine(machine domain.Machine) publicationSnapshot {
	var runtime *domain.Runtime
	if machine.Runtime != nil {
		runtime = cloneRuntime(machine.Runtime)
	}
	return publicationSnapshot{
		MachineID: machine.ID, MachineName: machine.Name, State: machine.State,
		AllowEgress: machine.AllowEgress, Runtime: runtime,
		Publications: append([]domain.PortPublication(nil), machine.Publications...),
	}
}

func publicationSnapshotEqual(current domain.Machine, planned publicationSnapshot) bool {
	return current.ID == planned.MachineID && current.Name == planned.MachineName && current.State == planned.State &&
		current.AllowEgress == planned.AllowEgress && reflect.DeepEqual(current.Runtime, planned.Runtime) &&
		reflect.DeepEqual(current.Publications, planned.Publications)
}

func sameHostPort(left, right domain.PortPublication) bool {
	return left.Protocol == right.Protocol && left.HostPort == right.HostPort
}

func endpoint(publication domain.PortPublication) string {
	return fmt.Sprintf("%s:%d", publication.ListenAddress, publication.HostPort)
}

func publicationUnsupported() error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "port publishing is not supported by this VM backend"}
}

func publicationNotFound(hostPort int) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeNotFound, Summary: "host port is not published",
		Fields: []diagnostic.Field{{Label: "host endpoint", Value: fmt.Sprintf("127.0.0.1:%d", hostPort)}},
		Hint:   "run 'vm publish list' to see active publications",
	}
}

func invalidPublicationPlan(problem string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "port publication plan is invalid",
		Fields: []diagnostic.Field{{Label: "problem", Value: problem}},
		Hint:   "create a new port publication plan before applying it", Cause: ErrInvalidPublicationPlan,
	}
}

func stalePublicationPlan(plan PublicationPlan, change string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "machine changed after port publication planning",
		Fields: []diagnostic.Field{{Label: "machine", Value: plan.snapshot.MachineName}, {Label: "operation", Value: string(plan.operation)}, {Label: "change", Value: change}},
		Hint:   "inspect the machine and retry the operation", Cause: ErrInvalidPublicationPlan,
	}
}

func publicationStateDisagreement(machine domain.Machine, publication domain.PortPublication, operation, saved, possible string, primary error, related ...error) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "machine runtime and saved state may disagree",
		Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "operation", Value: operation}, {Label: "host endpoint", Value: endpoint(publication)}, {Label: "saved state", Value: saved}, {Label: "possible runtime state", Value: possible}},
		Hint:   "inspect the machine before retrying", Cause: primary, Related: related,
	}
}
