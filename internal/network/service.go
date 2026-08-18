package network

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/mutation"
)

var (
	ErrInvalidLifecyclePlan     = errors.New("invalid network lifecycle plan")
	ErrRuntimeStateDisagreement = errors.New("network runtime and saved state disagree")
)

type LifecycleStore interface {
	ResolveNetwork(context.Context, string) (domain.Network, error)
	AddNetwork(context.Context, domain.Network) error
	RemoveNetworkIf(context.Context, string, func(domain.Network) error) (domain.Network, error)
}

type RuntimeDestroyer interface {
	Destroy(context.Context, domain.Network) error
}

type NetworkService struct {
	Store   LifecycleStore
	Runtime RuntimeDestroyer
	NewID   func() (string, error)
	Now     func() time.Time
}

func NewNetworkService(store LifecycleStore, runtime RuntimeDestroyer) NetworkService {
	return NetworkService{Store: store, Runtime: runtime, NewID: identifier.New, Now: time.Now}
}

type LifecycleOperation = mutation.Operation

const (
	OperationCreate  LifecycleOperation = "create"
	OperationDestroy LifecycleOperation = "destroy"
)

type LifecycleStep = mutation.Step

const (
	StepRegisterNetwork       LifecycleStep = "register-network"
	StepRemoveNetworkRecord   LifecycleStep = "remove-network-record"
	StepDestroyNetworkRuntime LifecycleStep = "destroy-network-runtime"
	StepRestoreNetworkRecord  LifecycleStep = "restore-network-record"
)

type LifecycleReconciliation = mutation.ReconciliationPolicy

const (
	ReconciliationNone           LifecycleReconciliation = "none"
	ReconciliationInspectRuntime LifecycleReconciliation = "inspect-network-runtime"
)

type CreationRequest struct {
	ID        string
	Name      string
	Bridge    string
	MTU       int
	Stack     string
	CreatedAt time.Time
}

type CreationPlan struct {
	valid          bool
	operation      LifecycleOperation
	network        domain.Network
	steps          []LifecycleStep
	reconciliation LifecycleReconciliation
}

func (p CreationPlan) Resource() mutation.ResourceRef {
	return mutation.ResourceRef{Kind: mutation.ResourceNetwork, ID: p.network.ID}
}

func (p CreationPlan) Operation() LifecycleOperation { return p.operation }
func (p CreationPlan) Network() domain.Network       { return p.network }
func (p CreationPlan) Steps() []LifecycleStep {
	return append([]LifecycleStep(nil), p.steps...)
}
func (p CreationPlan) Reconciliation() LifecycleReconciliation { return p.reconciliation }

func (s NetworkService) PlanCreation(request CreationRequest) (CreationPlan, error) {
	if s.Store == nil {
		return CreationPlan{}, invalidLifecyclePlan("network store is unavailable")
	}
	if request.MTU < 576 || request.MTU > 65535 {
		return CreationPlan{}, &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "network MTU is invalid",
			Fields: []diagnostic.Field{{Label: "received MTU", Value: strconv.Itoa(request.MTU)}, {Label: "expected range", Value: "576–65535"}},
		}
	}
	if request.Name == "" {
		return CreationPlan{}, &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "network name is required",
			Fields: []diagnostic.Field{{Label: "expected value", Value: "a non-empty network name"}},
		}
	}
	id := request.ID
	if id == "" {
		newID := s.NewID
		if newID == nil {
			newID = identifier.New
		}
		var err error
		id, err = newID()
		if err != nil {
			return CreationPlan{}, err
		}
	}
	bridge := request.Bridge
	if bridge == "" {
		bridge = BridgeNameForID(id)
	}
	createdAt := request.CreatedAt
	if createdAt.IsZero() {
		now := s.Now
		if now == nil {
			now = time.Now
		}
		createdAt = now().UTC()
	} else {
		createdAt = createdAt.UTC()
	}
	network := domain.Network{
		ID: id, Name: request.Name, Bridge: bridge, MTU: request.MTU,
		Stack: request.Stack, CreatedAt: createdAt,
	}
	return CreationPlan{
		valid: true, operation: OperationCreate, network: network,
		steps: []LifecycleStep{StepRegisterNetwork}, reconciliation: ReconciliationNone,
	}, nil
}

func (s NetworkService) ApplyCreation(ctx context.Context, plan CreationPlan) (domain.Network, error) {
	if err := s.validateCreationPlan(plan); err != nil {
		return domain.Network{}, err
	}
	if err := s.Store.AddNetwork(ctx, plan.network); err != nil {
		return domain.Network{}, err
	}
	return plan.network, nil
}

func (s NetworkService) Create(ctx context.Context, request CreationRequest) (domain.Network, error) {
	plan, err := s.PlanCreation(request)
	if err != nil {
		return domain.Network{}, err
	}
	return s.ApplyCreation(ctx, plan)
}

type DestructionRequest struct {
	Target            string
	AllowStackManaged bool
}

type DestructionPlan struct {
	valid             bool
	operation         LifecycleOperation
	network           domain.Network
	allowStackManaged bool
	steps             []LifecycleStep
	compensations     []LifecycleCompensation
	reconciliation    LifecycleReconciliation
}

type LifecycleCompensation struct {
	FailureStep LifecycleStep
	Steps       []LifecycleStep
}

func (p DestructionPlan) Resource() mutation.ResourceRef {
	return mutation.ResourceRef{Kind: mutation.ResourceNetwork, ID: p.network.ID}
}

func (p DestructionPlan) Operation() LifecycleOperation { return p.operation }
func (p DestructionPlan) Network() domain.Network       { return p.network }
func (p DestructionPlan) AllowsStackManaged() bool      { return p.allowStackManaged }
func (p DestructionPlan) Steps() []LifecycleStep {
	return append([]LifecycleStep(nil), p.steps...)
}
func (p DestructionPlan) Compensations() []LifecycleCompensation {
	result := make([]LifecycleCompensation, len(p.compensations))
	for index, compensation := range p.compensations {
		result[index] = compensation
		result[index].Steps = append([]LifecycleStep(nil), compensation.Steps...)
	}
	return result
}
func (p DestructionPlan) Reconciliation() LifecycleReconciliation { return p.reconciliation }

func (s NetworkService) PlanDestruction(ctx context.Context, request DestructionRequest) (DestructionPlan, error) {
	if s.Store == nil {
		return DestructionPlan{}, invalidLifecyclePlan("network store is unavailable")
	}
	network, err := s.Store.ResolveNetwork(ctx, request.Target)
	if err != nil {
		return DestructionPlan{}, err
	}
	if network.Stack != "" && !request.AllowStackManaged {
		return DestructionPlan{}, managedNetworkError(network)
	}
	plan := DestructionPlan{
		valid: true, operation: OperationDestroy, network: network,
		allowStackManaged: request.AllowStackManaged,
		steps:             []LifecycleStep{StepRemoveNetworkRecord},
		reconciliation:    ReconciliationNone,
	}
	if s.Runtime != nil {
		plan.steps = append(plan.steps, StepDestroyNetworkRuntime)
		plan.compensations = []LifecycleCompensation{{FailureStep: StepDestroyNetworkRuntime, Steps: []LifecycleStep{StepRestoreNetworkRecord}}}
		plan.reconciliation = ReconciliationInspectRuntime
	}
	return plan, nil
}

func (s NetworkService) ApplyDestruction(ctx context.Context, plan DestructionPlan) (domain.Network, error) {
	if err := s.validateDestructionPlan(plan); err != nil {
		return domain.Network{}, err
	}
	removed, err := s.Store.RemoveNetworkIf(ctx, plan.network.ID, func(current domain.Network) error {
		if !reflect.DeepEqual(current, plan.network) {
			return staleLifecyclePlan(plan.network, "saved network identity, ownership, or runtime locator changed")
		}
		return nil
	})
	if err != nil {
		return domain.Network{}, err
	}
	if s.Runtime == nil {
		return removed, nil
	}
	if err := s.Runtime.Destroy(ctx, removed); err != nil {
		if rollbackErr := s.Store.AddNetwork(context.WithoutCancel(ctx), removed); rollbackErr != nil {
			return domain.Network{}, &diagnostic.Error{
				Code: diagnostic.CodeInternal, Summary: "network runtime cleanup failed and its saved state could not be restored",
				Fields: []diagnostic.Field{{Label: "network", Value: removed.Name}, {Label: "possible saved state", Value: "deleted"}, {Label: "possible runtime state", Value: "present"}},
				Hint:   "inspect the state database and network namespace before retrying", Cause: err,
				Related: []error{rollbackErr, ErrRuntimeStateDisagreement},
			}
		}
		return domain.Network{}, &RuntimeCleanupError{Network: removed, Cause: err}
	}
	return removed, nil
}

func (s NetworkService) Destroy(ctx context.Context, request DestructionRequest) (domain.Network, error) {
	plan, err := s.PlanDestruction(ctx, request)
	if err != nil {
		return domain.Network{}, err
	}
	return s.ApplyDestruction(ctx, plan)
}

type RuntimeCleanupError struct {
	Network domain.Network
	Cause   error
}

func (e *RuntimeCleanupError) Error() string { return e.Cause.Error() }
func (e *RuntimeCleanupError) Unwrap() error { return e.Cause }

func (s NetworkService) validateCreationPlan(plan CreationPlan) error {
	if s.Store == nil {
		return invalidLifecyclePlan("network store is unavailable")
	}
	if !plan.valid || plan.operation != OperationCreate || plan.network.ID == "" || plan.network.Name == "" || plan.network.Bridge == "" || plan.network.CreatedAt.IsZero() {
		return invalidLifecyclePlan("network creation plan is uninitialized")
	}
	if plan.network.MTU < 576 || plan.network.MTU > 65535 || !reflect.DeepEqual(plan.steps, []LifecycleStep{StepRegisterNetwork}) {
		return invalidLifecyclePlan("network creation effects are invalid")
	}
	return nil
}

func (s NetworkService) validateDestructionPlan(plan DestructionPlan) error {
	if s.Store == nil {
		return invalidLifecyclePlan("network store is unavailable")
	}
	if !plan.valid || plan.operation != OperationDestroy || plan.network.ID == "" || plan.network.Name == "" {
		return invalidLifecyclePlan("network destruction plan is uninitialized")
	}
	if plan.network.Stack != "" && !plan.allowStackManaged {
		return invalidLifecyclePlan("managed network removal was not authorized")
	}
	wantSteps := []LifecycleStep{StepRemoveNetworkRecord}
	if s.Runtime != nil {
		wantSteps = append(wantSteps, StepDestroyNetworkRuntime)
	}
	if !reflect.DeepEqual(plan.steps, wantSteps) {
		return invalidLifecyclePlan("network destruction effects are invalid")
	}
	return nil
}

func invalidLifecyclePlan(problem string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "network lifecycle plan is invalid",
		Fields: []diagnostic.Field{{Label: "problem", Value: problem}},
		Hint:   "create a new network lifecycle plan before applying it", Cause: ErrInvalidLifecyclePlan,
	}
}

func staleLifecyclePlan(network domain.Network, change string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "network changed after lifecycle planning",
		Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "change", Value: change}},
		Hint:   "inspect the network and retry the operation", Cause: ErrInvalidLifecyclePlan,
	}
}

func managedNetworkError(network domain.Network) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeConflict, Summary: "network is managed by a stack",
		Fields: []diagnostic.Field{{Label: "network", Value: network.Name}, {Label: "stack", Value: network.Stack}},
		Hint:   "use 'vm stack down -f <path>' with the owning stack file",
	}
}
