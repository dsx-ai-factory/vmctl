// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/logging"
	"github.com/nvidia-dev/vmctl/internal/network"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

// MachineService is the application boundary for machine mutations. Domain
// machines remain passive snapshots; this service owns resolution, execution,
// recovery, and resource-specific lifecycle operations.
type MachineService struct {
	store        MachineServiceStore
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
	ClaimMachineOperation(context.Context, string) (func() error, error)
}

func NewMachineService(store MachineServiceStore, disk MachineDisk, runtime backend.VM, networks network.Manager, configs ...vmdconfig.VMDConfig) MachineService {
	config := vmdconfig.Default()
	if len(configs) > 0 && configs[0] != (vmdconfig.VMDConfig{}) {
		config = configs[0]
	}
	transitions := transitionService{Store: store, Backend: runtime, Network: networks, Config: config}
	publisher, _ := runtime.(backend.PortPublisher)
	attacher, _ := runtime.(backend.NetworkAttacher)
	attachmentObserver, _ := runtime.(backend.NetworkAttachmentObserver)
	attachmentCleaner, _ := runtime.(backend.NetworkAttachmentCleaner)
	nicManager, _ := networks.(network.NICManager)
	nicObserver, _ := networks.(network.NICObserver)
	publications := publicationService{Store: store, Runtime: publisher}
	return MachineService{
		store:        store,
		creation:     newCreationService(store, disk, transitions),
		cloning:      newCloneService(store, disk),
		transitions:  transitions,
		publications: publications,
		destruction: destructionService{
			Store: store, Transitions: transitions, Publications: publications,
		},
		attachments: attachmentService{Store: store, Runtime: attacher, Observer: attachmentObserver, Cleaner: attachmentCleaner, Networks: nicManager, NetworkObserver: nicObserver, Transitions: transitions},
	}
}

func (s MachineService) ReconcileNetworkAttachments(ctx context.Context, target string) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (domain.Machine, error) {
		return s.attachments.Reconcile(ctx, machineID)
	})
}

func (s MachineService) AttachNetwork(ctx context.Context, target string, nic domain.MachineNIC) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (domain.Machine, error) {
		return s.attachments.Attach(ctx, machineID, nic)
	})
}

// AttachStackNetwork executes one stack-up-planned live attachment. Stack
// ownership is explicit so this path cannot weaken the imperative attachment
// boundary for stack-managed machines.
func (s MachineService) AttachStackNetwork(ctx context.Context, target, stack string, nic domain.MachineNIC) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (domain.Machine, error) {
		return s.attachments.AttachStack(ctx, machineID, stack, nic)
	})
}

// UpdateStackNetworks replaces the desired NIC set of a stopped stack-owned
// machine after stack-up has planned and authorized the complete delta.
func (s MachineService) UpdateStackNetworks(ctx context.Context, target, stack string, expected, desired []domain.MachineNIC) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (domain.Machine, error) {
		return s.attachments.UpdateStack(ctx, machineID, stack, expected, desired)
	})
}

func (s MachineService) DetachNetwork(ctx context.Context, target, networkID string, force bool) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (domain.Machine, error) {
		return s.attachments.Detach(ctx, machineID, networkID, force)
	})
}

func (s MachineService) NetworkDetachRequiresRestart(ctx context.Context, target, networkID string) (bool, error) {
	return s.attachments.DetachRequiresRestart(ctx, target, networkID)
}

func (s MachineService) Clone(ctx context.Context, request CloneRequest) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, request.Source, func(machineID string) (domain.Machine, error) {
		request.Source = machineID
		change, err := s.cloning.prepare(ctx, request)
		if err != nil {
			return domain.Machine{}, err
		}
		return s.cloning.execute(ctx, change)
	})
}

func (s MachineService) Create(ctx context.Context, request CreationRequest) (domain.Machine, error) {
	if err := s.creation.validateRequest(request); err != nil {
		return domain.Machine{}, err
	}
	return withMachineOperationClaim(ctx, s.store, request.Machine.ID, func(string) (domain.Machine, error) {
		change, err := s.creation.prepare(ctx, request)
		if err != nil {
			return domain.Machine{}, err
		}
		return s.creation.execute(ctx, change, request)
	})
}

func (s MachineService) Start(ctx context.Context, target string, options ...backend.StartOptions) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (domain.Machine, error) {
		return s.start(ctx, machineID, options...)
	})
}

func (s MachineService) start(ctx context.Context, target string, options ...backend.StartOptions) (domain.Machine, error) {
	if err := s.recoverInterruptedStart(ctx, target); err != nil {
		return domain.Machine{}, err
	}
	change, err := s.transitions.prepareStart(ctx, target, options...)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.transitions.execute(ctx, change)
}

func (s MachineService) recoverInterruptedStart(ctx context.Context, target string) error {
	machine, err := s.transitions.Store.Resolve(ctx, target)
	if err != nil {
		return err
	}
	if machine.State != domain.MachineStopped || machine.Runtime == nil {
		return nil
	}
	originalPhase := machine.Runtime.Phase
	if originalPhase != domain.RuntimePrepared && originalPhase != domain.RuntimeLaunching && originalPhase != domain.RuntimeCleaning {
		return nil
	}

	identityObserver, ok := s.transitions.Backend.(interface {
		RuntimeIdentity(context.Context, domain.Machine) (domain.ProcessIdentity, bool, error)
	})
	if !ok {
		return &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "interrupted machine start cannot be inspected",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: machine.Runtime.Generation}},
			Hint:   "retry with a runtime provider that supports process identity inspection",
		}
	}
	identity, alive, err := identityObserver.RuntimeIdentity(ctx, machine)
	if err != nil {
		return err
	}
	if alive && !identity.Complete() {
		return &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "interrupted machine start has an incomplete process identity",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: machine.Runtime.Generation}},
			Hint:   "inspect the pending machine runtime before retrying",
		}
	}
	savedIdentity := domain.ProcessIdentity{PID: machine.Runtime.PID, StartTime: machine.Runtime.ProcessStartTime, HostBootID: machine.Runtime.HostBootID}
	if alive && !savedIdentity.Complete() {
		generation := machine.Runtime.Generation
		phase := machine.Runtime.Phase
		machine, err = s.transitions.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
			if current.State != domain.MachineStopped || current.Runtime == nil ||
				current.Runtime.Generation != generation || current.Runtime.Phase != phase {
				return stateRace("recover start", current, "the interrupted runtime generation")
			}
			current.Runtime = cloneRuntime(current.Runtime)
			current.Runtime.PID = identity.PID
			current.Runtime.ProcessStartTime = identity.StartTime
			current.Runtime.HostBootID = identity.HostBootID
			return nil
		})
		if err != nil {
			return &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "interrupted machine start process identity could not be saved",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: generation}}, Cause: err,
			}
		}
	}
	if !alive && !savedIdentity.Complete() && originalPhase != domain.RuntimePrepared {
		launchObserver, ok := s.transitions.Backend.(interface {
			RuntimeLaunchPresent(context.Context, domain.Machine) (bool, error)
		})
		if !ok {
			return &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "interrupted machine launch cannot be inspected",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: machine.Runtime.Generation}},
				Hint:   "retry with a runtime provider that supports launch inspection",
			}
		}
		present, observeErr := launchObserver.RuntimeLaunchPresent(ctx, machine)
		if observeErr != nil {
			return observeErr
		}
		if present {
			return &diagnostic.Error{
				Code: diagnostic.CodeConflict, Summary: "interrupted machine launch is still active",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: machine.Runtime.Generation}},
				Hint:   "wait for runtime reconciliation before retrying the start",
			}
		}
	}
	_, err = s.kill(ctx, machine.ID)
	return err
}

func (s MachineService) Stop(ctx context.Context, target string) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (domain.Machine, error) {
		return s.stop(ctx, machineID)
	})
}

func (s MachineService) stop(ctx context.Context, target string) (domain.Machine, error) {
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
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (domain.Machine, error) {
		return s.restart(ctx, machineID, force)
	})
}

func (s MachineService) restart(ctx context.Context, target string, force bool) (domain.Machine, error) {
	machine, err := s.transitions.Store.Resolve(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	logging.Debug(ctx, "machine runtime restart entered", append(runtimeLogArguments(machine), "forced", force)...)
	var options []backend.StartOptions
	if machine.Runtime != nil && machine.Runtime.Accelerator != "" {
		options = []backend.StartOptions{{Accelerator: machine.Runtime.Accelerator}}
	}
	if force {
		_, err = s.kill(ctx, target)
	} else {
		_, err = s.stop(ctx, target)
	}
	if err != nil {
		return domain.Machine{}, err
	}
	restarted, err := s.start(ctx, target, options...)
	if err == nil {
		logging.Debug(ctx, "machine runtime restart completed", append(runtimeLogArguments(restarted), "forced", force)...)
	}
	return restarted, err
}

// Kill forcibly stops a machine through the machine-specific lifecycle
// capability without expanding a cross-resource service interface.
func (s MachineService) Kill(ctx context.Context, target string) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (domain.Machine, error) {
		return s.kill(ctx, machineID)
	})
}

func (s MachineService) kill(ctx context.Context, target string) (domain.Machine, error) {
	change, err := s.transitions.prepareKill(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.transitions.execute(ctx, change)
}

func (s MachineService) Freeze(ctx context.Context, target string) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (domain.Machine, error) {
		return s.freeze(ctx, machineID)
	})
}

func (s MachineService) freeze(ctx context.Context, target string) (domain.Machine, error) {
	change, err := s.transitions.prepareFreeze(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.transitions.execute(ctx, change)
}

func (s MachineService) Unfreeze(ctx context.Context, target string) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (domain.Machine, error) {
		return s.unfreeze(ctx, machineID)
	})
}

func (s MachineService) unfreeze(ctx context.Context, target string) (domain.Machine, error) {
	change, err := s.transitions.prepareUnfreeze(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.transitions.execute(ctx, change)
}

func (s MachineService) Publish(ctx context.Context, target string, publication domain.PortPublication) (PublicationResult, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (PublicationResult, error) {
		change, err := s.publications.preparePublish(ctx, machineID, publication)
		if err != nil {
			return PublicationResult{}, err
		}
		return s.publications.execute(ctx, change)
	})
}

func (s MachineService) Unpublish(ctx context.Context, hostPort int) (PublicationResult, error) {
	change, err := s.publications.prepareUnpublish(ctx, hostPort)
	if err != nil {
		return PublicationResult{}, err
	}
	claimedMachineID := change.snapshot.MachineID
	return withMachineOperationClaim(ctx, s.store, claimedMachineID, func(string) (PublicationResult, error) {
		current, err := s.publications.prepareUnpublish(ctx, hostPort)
		if err != nil {
			return PublicationResult{}, err
		}
		if current.snapshot.MachineID != claimedMachineID {
			return PublicationResult{}, publicationChanged(current, "host port owner changed while waiting for the machine operation claim")
		}
		return s.publications.execute(ctx, current)
	})
}

func (s MachineService) ListPublications(ctx context.Context, target string) ([]PublicationResult, error) {
	return s.publications.List(ctx, target)
}

func (s MachineService) ClearPublications(ctx context.Context, target string) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (domain.Machine, error) {
		return s.publications.Clear(ctx, machineID)
	})
}

func (s MachineService) Destroy(ctx context.Context, request DestructionRequest) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, request.Target, func(machineID string) (domain.Machine, error) {
		request.Target = machineID
		change, err := s.destruction.prepare(ctx, request)
		if err != nil {
			return domain.Machine{}, err
		}
		return s.destruction.execute(ctx, change)
	})
}

func withExistingMachineOperationClaim[T any](ctx context.Context, store MachineServiceStore, target string, operation func(string) (T, error)) (T, error) {
	if store == nil {
		return operation(target)
	}
	machine, err := store.Resolve(ctx, target)
	if err != nil {
		var zero T
		return zero, err
	}
	return withMachineOperationClaim(ctx, store, machine.ID, operation)
}

func withMachineOperationClaim[T any](ctx context.Context, store MachineServiceStore, machineID string, operation func(string) (T, error)) (_ T, returnErr error) {
	if store == nil {
		return operation(machineID)
	}
	release, err := store.ClaimMachineOperation(ctx, machineID)
	if err != nil {
		var zero T
		return zero, err
	}
	defer func() {
		if releaseErr := release(); releaseErr != nil {
			if returnErr == nil {
				returnErr = releaseErr
			} else {
				returnErr = diagnostic.WithRelated(returnErr, releaseErr)
			}
		}
	}()
	return operation(machineID)
}
