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
	creation    creationService
	transitions transitionService
}

func NewMachineService(store CreationStore, disk DiskPreparer, runtime backend.VM, networks network.Manager) MachineService {
	transitions := transitionService{Store: store, Backend: runtime, Network: networks}
	return MachineService{
		creation:    newCreationService(store, disk, transitions),
		transitions: transitions,
	}
}

func (s MachineService) PlanCreation(request CreationRequest) (CreationPlan, error) {
	return s.creation.PlanCreation(request)
}

func (s MachineService) ApplyCreation(ctx context.Context, plan CreationPlan, request CreationRequest) (domain.Machine, error) {
	return s.creation.ApplyCreation(ctx, plan, request)
}

func (s MachineService) PlanStart(target string, options ...backend.StartOptions) (Plan, error) {
	return s.transitions.PlanStart(target, options...)
}

func (s MachineService) PlanStop(target string) (Plan, error) {
	return s.transitions.PlanStop(target)
}

func (s MachineService) PlanKill(target string) (Plan, error) {
	return s.transitions.PlanKill(target)
}

func (s MachineService) PlanFreeze(target string) (Plan, error) {
	return s.transitions.PlanFreeze(target)
}

func (s MachineService) PlanUnfreeze(target string) (Plan, error) {
	return s.transitions.PlanUnfreeze(target)
}

func (s MachineService) Apply(ctx context.Context, plan Plan) (domain.Machine, error) {
	return s.transitions.Apply(ctx, plan)
}

func (s MachineService) Start(ctx context.Context, target string, options ...backend.StartOptions) (domain.Machine, error) {
	plan, err := s.PlanStart(target, options...)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

func (s MachineService) Stop(ctx context.Context, target string) (domain.Machine, error) {
	plan, err := s.PlanStop(target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

// Kill, Freeze, and Unfreeze are machine-specific lifecycle capabilities. They
// live on MachineService without expanding a cross-resource service interface.
func (s MachineService) Kill(ctx context.Context, target string) (domain.Machine, error) {
	plan, err := s.PlanKill(target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

func (s MachineService) Freeze(ctx context.Context, target string) (domain.Machine, error) {
	plan, err := s.PlanFreeze(target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}

func (s MachineService) Unfreeze(ctx context.Context, target string) (domain.Machine, error) {
	plan, err := s.PlanUnfreeze(target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Apply(ctx, plan)
}
