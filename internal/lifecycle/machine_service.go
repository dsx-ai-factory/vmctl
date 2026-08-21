package lifecycle

import (
	"context"

	"github.com/awrenn/vm/internal/backend"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/network"
)

// MachineService is the application boundary for machine mutations. Domain
// machines remain passive snapshots; this service owns resolution, execution,
// recovery, and resource-specific lifecycle operations.
type MachineService struct {
	creation     creationService
	cloning      cloneService
	transitions  transitionService
	publications publicationService
	destruction  destructionService
	attachments  attachmentService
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
	attacher, _ := runtime.(backend.NetworkAttacher)
	nicManager, _ := networks.(network.NICManager)
	publications := publicationService{Store: store, Runtime: publisher}
	return MachineService{
		creation:     newCreationService(store, disk, transitions),
		cloning:      newCloneService(store, disk),
		transitions:  transitions,
		publications: publications,
		destruction: destructionService{
			Store: store, Transitions: transitions, Publications: publications,
		},
		attachments: attachmentService{Store: store, Runtime: attacher, Networks: nicManager, Transitions: transitions},
	}
}

func (s MachineService) AttachNetwork(ctx context.Context, target string, nic domain.MachineNIC) (domain.Machine, error) {
	return s.attachments.Attach(ctx, target, nic)
}

// AttachStackNetwork executes one stack-up-planned live attachment. Stack
// ownership is explicit so this path cannot weaken the imperative attachment
// boundary for stack-managed machines.
func (s MachineService) AttachStackNetwork(ctx context.Context, target, stack string, nic domain.MachineNIC) (domain.Machine, error) {
	return s.attachments.AttachStack(ctx, target, stack, nic)
}

// UpdateStackNetworks replaces the desired NIC set of a stopped stack-owned
// machine after stack-up has planned and authorized the complete delta.
func (s MachineService) UpdateStackNetworks(ctx context.Context, target, stack string, expected, desired []domain.MachineNIC) (domain.Machine, error) {
	return s.attachments.UpdateStack(ctx, target, stack, expected, desired)
}

func (s MachineService) DetachNetwork(ctx context.Context, target, networkID string, force bool) (domain.Machine, error) {
	return s.attachments.Detach(ctx, target, networkID, force)
}

func (s MachineService) NetworkDetachRequiresRestart(ctx context.Context, target, networkID string) (bool, error) {
	return s.attachments.DetachRequiresRestart(ctx, target, networkID)
}

func (s MachineService) Clone(ctx context.Context, request CloneRequest) (domain.Machine, error) {
	change, err := s.cloning.prepare(ctx, request)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.cloning.execute(ctx, change)
}

func (s MachineService) Create(ctx context.Context, request CreationRequest) (domain.Machine, error) {
	change, err := s.creation.prepare(ctx, request)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.creation.execute(ctx, change, request)
}

func (s MachineService) Start(ctx context.Context, target string, options ...backend.StartOptions) (domain.Machine, error) {
	change, err := s.transitions.prepareStart(ctx, target, options...)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.transitions.execute(ctx, change)
}

func (s MachineService) Stop(ctx context.Context, target string) (domain.Machine, error) {
	change, err := s.transitions.prepareStop(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.transitions.execute(ctx, change)
}

// Restart applies the requested shutdown policy and then starts the same
// machine. It is the shared lifecycle operation used by both the CLI and BMC
// power broker.
func (s MachineService) Restart(ctx context.Context, target string, force bool) (domain.Machine, error) {
	var err error
	if force {
		_, err = s.Kill(ctx, target)
	} else {
		_, err = s.Stop(ctx, target)
	}
	if err != nil {
		return domain.Machine{}, err
	}
	return s.Start(ctx, target)
}

// Kill, Freeze, and Unfreeze are machine-specific lifecycle capabilities. They
// live on MachineService without expanding a cross-resource service interface.
func (s MachineService) Kill(ctx context.Context, target string) (domain.Machine, error) {
	change, err := s.transitions.prepareKill(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.transitions.execute(ctx, change)
}

func (s MachineService) Freeze(ctx context.Context, target string) (domain.Machine, error) {
	change, err := s.transitions.prepareFreeze(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.transitions.execute(ctx, change)
}

func (s MachineService) Unfreeze(ctx context.Context, target string) (domain.Machine, error) {
	change, err := s.transitions.prepareUnfreeze(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.transitions.execute(ctx, change)
}

func (s MachineService) Publish(ctx context.Context, target string, publication domain.PortPublication) (PublicationResult, error) {
	change, err := s.publications.preparePublish(ctx, target, publication)
	if err != nil {
		return PublicationResult{}, err
	}
	return s.publications.execute(ctx, change)
}

func (s MachineService) Unpublish(ctx context.Context, hostPort int) (PublicationResult, error) {
	change, err := s.publications.prepareUnpublish(ctx, hostPort)
	if err != nil {
		return PublicationResult{}, err
	}
	return s.publications.execute(ctx, change)
}

func (s MachineService) ListPublications(ctx context.Context, target string) ([]PublicationResult, error) {
	return s.publications.List(ctx, target)
}

func (s MachineService) ClearPublications(ctx context.Context, target string) (domain.Machine, error) {
	return s.publications.Clear(ctx, target)
}

func (s MachineService) Destroy(ctx context.Context, request DestructionRequest) (domain.Machine, error) {
	change, err := s.destruction.prepare(ctx, request)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.destruction.execute(ctx, change)
}
