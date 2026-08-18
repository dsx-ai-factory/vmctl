package lifecycle

import (
	"context"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/network"
)

// MachineService is the application boundary for machine mutations. Domain
// machines remain passive snapshots; this service owns resolution, planning,
// application, compensation, and resource-specific lifecycle operations.
type MachineService struct {
	creation     creationService
	cloning      cloneService
	transitions  transitionService
	publications publicationService
	destruction  destructionService
}

type MachineServiceStore interface {
	CreationStore
	CloneStore
	PublicationStore
	DestructionStore
}

func NewMachineService(store MachineServiceStore, disk MachineDisk, runtime backend.VM, networks network.Manager) MachineService {
	transitions := transitionService{Store: store, Backend: runtime, Network: networks}
	publisher, _ := runtime.(backend.PortPublisher)
	publications := publicationService{Store: store, Runtime: publisher}
	return MachineService{
		creation:     newCreationService(store, disk, transitions),
		cloning:      newCloneService(store, disk),
		transitions:  transitions,
		publications: publications,
		destruction: destructionService{
			Store: store, Transitions: transitions, Publications: publications,
		},
	}
}

func (s MachineService) PlanClone(ctx context.Context, request CloneRequest) (ClonePlan, error) {
	return s.cloning.Plan(ctx, request)
}

func (s MachineService) ApplyClone(ctx context.Context, plan ClonePlan) (domain.Machine, error) {
	return s.cloning.Apply(ctx, plan)
}

func (s MachineService) Clone(ctx context.Context, request CloneRequest) (domain.Machine, error) {
	plan, err := s.PlanClone(ctx, request)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.ApplyClone(ctx, plan)
}

func (s MachineService) PlanCreation(ctx context.Context, request CreationRequest) (CreationPlan, error) {
	return s.creation.PlanCreation(ctx, request)
}

func (s MachineService) ApplyCreation(ctx context.Context, plan CreationPlan, request CreationRequest) (domain.Machine, error) {
	return s.creation.ApplyCreation(ctx, plan, request)
}

func (s MachineService) PlanStart(ctx context.Context, target string, options ...backend.StartOptions) (Plan, error) {
	return s.transitions.PlanStart(ctx, target, options...)
}

func (s MachineService) PlanStop(ctx context.Context, target string) (Plan, error) {
	return s.transitions.PlanStop(ctx, target)
}

func (s MachineService) PlanKill(ctx context.Context, target string) (Plan, error) {
	return s.transitions.PlanKill(ctx, target)
}

func (s MachineService) PlanFreeze(ctx context.Context, target string) (Plan, error) {
	return s.transitions.PlanFreeze(ctx, target)
}

func (s MachineService) PlanUnfreeze(ctx context.Context, target string) (Plan, error) {
	return s.transitions.PlanUnfreeze(ctx, target)
}

func (s MachineService) Apply(ctx context.Context, plan Plan) (domain.Machine, error) {
	return s.transitions.Apply(ctx, plan)
}

func (s MachineService) Start(ctx context.Context, target string, options ...backend.StartOptions) (domain.Machine, error) {
	plan, err := s.PlanStart(ctx, target, options...)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

func (s MachineService) Stop(ctx context.Context, target string) (domain.Machine, error) {
	plan, err := s.PlanStop(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

// Kill, Freeze, and Unfreeze are machine-specific lifecycle capabilities. They
// live on MachineService without expanding a cross-resource service interface.
func (s MachineService) Kill(ctx context.Context, target string) (domain.Machine, error) {
	plan, err := s.PlanKill(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

func (s MachineService) Freeze(ctx context.Context, target string) (domain.Machine, error) {
	plan, err := s.PlanFreeze(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

func (s MachineService) Unfreeze(ctx context.Context, target string) (domain.Machine, error) {
	plan, err := s.PlanUnfreeze(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

// Publish, Unpublish, ListPublications, and ClearPublications are
// machine-specific runtime capabilities. Their typed plans keep QMP and
// saved-state coordination out of command adapters without expanding a
// cross-resource lifecycle interface.
func (s MachineService) PlanPublish(ctx context.Context, target string, publication domain.PortPublication) (PublicationPlan, error) {
	return s.publications.PlanPublish(ctx, target, publication)
}

func (s MachineService) PlanUnpublish(ctx context.Context, hostPort int) (PublicationPlan, error) {
	return s.publications.PlanUnpublish(ctx, hostPort)
}

func (s MachineService) ApplyPublication(ctx context.Context, plan PublicationPlan) (PublicationResult, error) {
	return s.publications.Apply(ctx, plan)
}

func (s MachineService) Publish(ctx context.Context, target string, publication domain.PortPublication) (PublicationResult, error) {
	plan, err := s.PlanPublish(ctx, target, publication)
	if err != nil {
		return PublicationResult{}, err
	}
	return s.ApplyPublication(ctx, plan)
}

func (s MachineService) Unpublish(ctx context.Context, hostPort int) (PublicationResult, error) {
	plan, err := s.PlanUnpublish(ctx, hostPort)
	if err != nil {
		return PublicationResult{}, err
	}
	return s.ApplyPublication(ctx, plan)
}

func (s MachineService) ListPublications(ctx context.Context, target string) ([]PublicationResult, error) {
	return s.publications.List(ctx, target)
}

func (s MachineService) ClearPublications(ctx context.Context, target string) (domain.Machine, error) {
	return s.publications.Clear(ctx, target)
}

func (s MachineService) PlanDestruction(ctx context.Context, request DestructionRequest) (DestructionPlan, error) {
	return s.destruction.Plan(ctx, request)
}

func (s MachineService) ApplyDestruction(ctx context.Context, plan DestructionPlan) (domain.Machine, error) {
	return s.destruction.Apply(ctx, plan)
}

func (s MachineService) Destroy(ctx context.Context, request DestructionRequest) (domain.Machine, error) {
	plan, err := s.PlanDestruction(ctx, request)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.ApplyDestruction(ctx, plan)
}
