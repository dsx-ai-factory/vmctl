// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"reflect"
	"time"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/bootselection"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/invocation"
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
	RecoveryStore
	CreationStore
	CloneStore
	PublicationStore
	DestructionStore
	ClaimMachineOperation(context.Context, string) (func() error, error)
	PowerOperation(context.Context, string) (domain.PowerOperation, error)
	FailPowerOperation(context.Context, string, string, string, domain.PowerAction, string) error
	FailPowerRestart(context.Context, string, string, string, domain.PowerAction, string) error
}

type machineOperationTryClaimer interface {
	TryClaimMachineOperation(context.Context, string) (func() error, bool, error)
}

type machineControlContextStore interface {
	MachineControlContext(context.Context, string, bool) (context.Context, func(), error)
	MachineControlClaimed(context.Context)
	MachineControlNeedsCleanup(context.Context) bool
}

// MachineDependencies is the complete construction-time lifecycle policy.
// The same value is used for foreground, device, BMC and recovery entry points.
type MachineDependencies struct {
	Store       MachineServiceStore
	Disk        MachineDisk
	Backend     backend.VM
	Network     network.Manager
	Config      vmdconfig.VMDConfig
	BeforeStart func(context.Context, domain.Machine) error
	Media       MediaCleaner
}

func NewMachineService(store MachineServiceStore, disk MachineDisk, runtime backend.VM, networks network.Manager, configs ...vmdconfig.VMDConfig) MachineService {
	config := vmdconfig.Default()
	if len(configs) > 0 && configs[0] != (vmdconfig.VMDConfig{}) {
		config = configs[0]
	}
	return NewMachineServiceWithDependencies(MachineDependencies{Store: store, Disk: disk, Backend: runtime, Network: networks, Config: config})
}

func NewMachineServiceWithDependencies(deps MachineDependencies) MachineService {
	store, disk, runtime, networks := deps.Store, deps.Disk, deps.Backend, deps.Network
	config := deps.Config
	if config == (vmdconfig.VMDConfig{}) {
		config = vmdconfig.Default()
	}
	transitions := transitionService{Store: store, StateDirectory: store.Dir(), Backend: runtime, Network: networks, Config: config, BeforeStart: deps.BeforeStart}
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
			Store: store, Transitions: transitions, Publications: publications, Media: deps.Media,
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
	if machine.MediaBootAttempt != nil && machine.MediaBootAttempt.Generation == machine.Runtime.Generation && machine.MediaBootAttempt.State == domain.MediaBootUncertain {
		return bootselection.Uncertain(machine)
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
	return s.withMachineControl(ctx, target, false, s.stop)
}

func (s MachineService) stop(ctx context.Context, target string) (domain.Machine, error) {
	change, err := s.transitions.prepareStop(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	return s.transitions.execute(ctx, change)
}

// Restart applies the requested shutdown policy and then starts the same
// machine. It is the synchronous lifecycle operation used by the CLI.
func (s MachineService) Restart(ctx context.Context, target string, force bool) (domain.Machine, error) {
	return s.withMachineControl(ctx, target, force, func(ctx context.Context, machineID string) (_ domain.Machine, returnErr error) {
		before, err := s.transitions.Store.Resolve(ctx, machineID)
		if err != nil {
			return domain.Machine{}, err
		}
		// An ordinary CLI joining acknowledged intent is only an observer.
		// Explicit force takes over its shutdown policy and request lifetime.
		ownsIntent := before.Restart == nil || force
		defer func() {
			if !ownsIntent || !errors.Is(context.Cause(ctx), invocation.ErrClientDisconnected) {
				return
			}
			finalizeCtx, cancel := s.transitions.transitionFinalizationContext(ctx)
			defer cancel()
			_, cancelErr := s.clearRestartIntent(finalizeCtx, machineID, true)
			if returnErr == nil {
				returnErr = ctx.Err()
			}
			returnErr = diagnostic.WithRelated(returnErr, cancelErr)
		}()
		if _, err := s.beginRestart(ctx, machineID, force); err != nil {
			return domain.Machine{}, err
		}
		return s.resumeRestart(ctx, machineID)
	})
}

// RequestRestart durably records restart intent without stopping the current
// runtime. Daemon-owned callers use this as the acknowledgement boundary and
// ask background reconciliation to execute the saved restart afterward.
func (s MachineService) RequestRestart(ctx context.Context, target string, force bool) (domain.Machine, error) {
	return s.RequestRestartForRuntime(ctx, target, force, "")
}

// RequestRestartForRuntime reserves a restart only while the original runtime
// still owns the machine. Checking under its claim makes recovery replay-safe.
func (s MachineService) RequestRestartForRuntime(ctx context.Context, target string, force bool, generation string) (domain.Machine, error) {
	return s.RequestPowerRestart(ctx, target, force, generation, "")
}

// RequestPowerRestart associates BMC-owned intent with its durable operation.
func (s MachineService) RequestPowerRestart(ctx context.Context, target string, force bool, generation, operationID string) (domain.Machine, error) {
	if force {
		return s.withMachineControl(ctx, target, true, func(ctx context.Context, machineID string) (domain.Machine, error) {
			return s.beginRestartForRuntime(ctx, machineID, true, generation, operationID)
		})
	}
	return withExistingMachineOperationClaim(ctx, s.store, target, func(machineID string) (domain.Machine, error) {
		return s.beginRestartForRuntime(ctx, machineID, force, generation, operationID)
	})
}

// ReconcileRestart resumes a restart using only its durable database intent
// and observed runtime state. It is the daemon-recovery entry point; callers
// do not need to remember or replay the original restart request.
func (s MachineService) ReconcileRestart(ctx context.Context, target string) (domain.Machine, error) {
	// Recovery must remain interruptible by a foreground force request, even
	// when it starts after that request has begun waiting for the claim.
	return s.withMachineControlContext(ctx, target, false, func(ctx context.Context, machineID string) (domain.Machine, error) {
		return withExistingMachineReconciliationClaim(ctx, s.store, machineID, func(machineID string) (domain.Machine, error) {
			return s.resumeRestart(ctx, machineID)
		})
	})
}

func (s MachineService) beginRestart(ctx context.Context, target string, force bool) (domain.Machine, error) {
	return s.beginRestartForRuntime(ctx, target, force, "", "")
}

func (s MachineService) beginRestartForRuntime(ctx context.Context, target string, force bool, expectedGeneration, operationID string) (domain.Machine, error) {
	machine, err := s.transitions.Store.Resolve(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	// A replacement generation prevents starting another reboot, but it must
	// not suppress a forced-policy upgrade of this operation's existing intent
	// while that replacement is still booting.
	ownedRestart := operationID != "" && machine.Restart != nil && machine.Restart.PowerOperationID == operationID
	if expectedGeneration != "" && machine.Runtime != nil && machine.Runtime.Generation != expectedGeneration && !ownedRestart {
		return machine, nil
	}
	if bootselection.AwaitingReview(machine) {
		return domain.Machine{}, bootselection.Uncertain(machine)
	}
	if machine.Restart != nil {
		if (force && !machine.Restart.Force) || (operationID != "" && machine.Restart.PowerOperationID != operationID) {
			return s.transitions.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
				if current.Restart == nil {
					return stateRace("force restart", current, "the pending restart intent")
				}
				current.Restart.Force = current.Restart.Force || force
				if operationID != "" {
					current.Restart.PowerOperationID = operationID
				}
				return nil
			})
		}
		return machine, nil
	}
	if machine.Runtime == nil || (machine.Runtime.Phase != domain.RuntimeRunning && !(force && machine.Runtime.Phase == domain.RuntimeCleaning)) ||
		(machine.State != domain.MachineRunning && machine.State != domain.MachineFrozen) {
		return domain.Machine{}, invalid("restart", &machine, "running or frozen with a running runtime")
	}
	logging.Debug(ctx, "machine runtime restart entered", append(runtimeLogArguments(machine), "forced", force)...)
	options, err := normalizedStartOptions(backend.StartOptions{Accelerator: machine.Runtime.Accelerator})
	if err != nil {
		return domain.Machine{}, err
	}
	generation := machine.Runtime.Generation
	phase := machine.Runtime.Phase
	state := machine.State
	bootOnceNetwork := machine.PendingBootOnceNetwork
	mediaBoot := machine.PendingMediaBoot
	prepared, err := s.transitions.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.Restart != nil {
			return nil
		}
		if current.State != state || current.Runtime == nil || current.Runtime.Generation != generation ||
			current.Runtime.Phase != phase {
			return stateRace("prepare restart", current, "the selected running runtime generation")
		}
		current.Restart = &domain.MachineRestart{
			PowerOperationID: operationID,
			Force:            force, Accelerator: options.Accelerator, BootOnceNetwork: current.PendingBootOnceNetwork,
			MediaBoot: current.PendingMediaBoot,
		}
		current.PendingBootOnceNetwork = false
		current.PendingMediaBoot = nil
		return nil
	})
	if err == nil {
		return prepared, nil
	}
	observed, observeErr := s.transitions.Store.Resolve(context.WithoutCancel(ctx), machine.ID)
	if observeErr == nil && observed.Restart != nil && observed.Restart.Force == force &&
		observed.Restart.Accelerator == options.Accelerator &&
		observed.Restart.BootOnceNetwork == bootOnceNetwork && reflect.DeepEqual(observed.Restart.MediaBoot, mediaBoot) {
		return observed, nil
	}
	return domain.Machine{}, diagnostic.WithRelated(err, observeErr)
}

func (s MachineService) resumeRestart(ctx context.Context, target string) (domain.Machine, error) {
	machine, err := s.transitions.Store.Resolve(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	if machine.Restart == nil {
		return machine, nil
	}
	if machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen {
		machine, err = s.shutdownRestartRuntime(ctx, machine)
		if err != nil {
			return domain.Machine{}, err
		}
	}
	if machine.State != domain.MachineStopped {
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "durable machine restart has an invalid saved state",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}},
			Hint:   "inspect the machine restart record before retrying reconciliation",
		}
	}
	restarted, err := s.resumeRestartStart(ctx, machine)
	if err == nil && restarted.Restart == nil {
		logging.Debug(ctx, "machine runtime restart completed", append(runtimeLogArguments(restarted), "forced", machine.Restart.Force)...)
	}
	return restarted, err
}

func (s MachineService) shutdownRestartRuntime(ctx context.Context, machine domain.Machine) (_ domain.Machine, returnErr error) {
	restart := machine.Restart
	if restart == nil || machine.Runtime == nil {
		return domain.Machine{}, &diagnostic.Error{
			Code: diagnostic.CodeConflict, Summary: "durable machine restart lost its current runtime",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
			Hint:   "retry machine reconciliation after inspecting the saved runtime",
		}
	}
	op := operationStop
	if restart.Force {
		op = operationKill
	}
	change := newTransition(op, machine, domain.MachineStopped)
	change.releaseNetwork = s.transitions.Network != nil
	change.resumeBeforeStop = machine.State == domain.MachineFrozen && !restart.Force
	resumed := false
	defer func() {
		if !resumed || (!errors.Is(context.Cause(ctx), invocation.ErrClientDisconnected) && !errors.Is(context.Cause(ctx), invocation.ErrOperationPreempted)) {
			return
		}
		finalizeCtx, cancel := s.transitions.transitionFinalizationContext(ctx)
		defer cancel()
		_, finalizeErr := s.transitions.relinquishShutdown(finalizeCtx, machine, true)
		if returnErr == nil {
			returnErr = ctx.Err()
		}
		returnErr = diagnostic.WithRelated(returnErr, finalizeErr)
	}()
	if machine.Runtime.Phase != domain.RuntimeCleaning {
		var err error
		machine, err = s.transitions.markRuntimeCleaning(ctx, change, machine)
		if err != nil {
			return domain.Machine{}, err
		}
	}

	shutdownComplete := false
	if observer, ok := s.transitions.Backend.(interface {
		RuntimeIdentity(context.Context, domain.Machine) (domain.ProcessIdentity, bool, error)
	}); ok {
		_, alive, observeErr := observer.RuntimeIdentity(ctx, machine)
		if observeErr != nil {
			return domain.Machine{}, observeErr
		}
		shutdownComplete = !alive
	}
	var shutdownErr error
	if !shutdownComplete {
		if change.resumeBeforeStop {
			if err := s.transitions.Backend.Unfreeze(ctx, machine); err != nil {
				return domain.Machine{}, err
			}
			resumed = true
		}
		timeout := s.transitions.config().GracefulShutdownTimeout
		if restart.Force {
			timeout = s.transitions.config().ForcedShutdownTimeout
		}
		deadline := time.Now().Add(timeout)
		if restart.PowerOperationID != "" {
			operation, err := s.store.PowerOperation(ctx, restart.PowerOperationID)
			if err != nil {
				return domain.Machine{}, err
			}
			if operation.Phase == "waiting_shutdown" {
				// Requeued reconciliation must not acquire the machine claim
				// for another full shutdown budget after the observer expires.
				// Retaining this deadline lets terminalization disarm the intent.
				deadline = operation.UpdatedAt.Add(timeout)
			}
		}
		shutdownCtx, cancelShutdown := context.WithDeadline(ctx, deadline)
		if restart.Force {
			shutdownErr = s.transitions.Backend.Kill(shutdownCtx, machine)
		} else {
			shutdownErr = s.transitions.Backend.Stop(shutdownCtx, machine)
		}
		cancelShutdown()
	}

	finalizeCtx, cancelFinalize := s.transitions.transitionFinalizationContext(ctx)
	defer cancelFinalize()
	if shutdownErr != nil {
		observer, ok := s.transitions.Backend.(interface {
			RuntimeIdentity(context.Context, domain.Machine) (domain.ProcessIdentity, bool, error)
		})
		if !ok {
			return domain.Machine{}, shutdownErr
		}
		_, alive, observeErr := observer.RuntimeIdentity(finalizeCtx, machine)
		if observeErr != nil || alive {
			return domain.Machine{}, diagnostic.WithRelated(shutdownErr, observeErr)
		}
	}
	if change.releaseNetwork {
		if err := s.transitions.Network.Release(finalizeCtx, runtimeAttachment(machine.Runtime)); err != nil {
			return domain.Machine{}, &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "restarting machine networking could not be released",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: machine.Runtime.Generation}}, Cause: err,
			}
		}
	}
	generation := machine.Runtime.Generation
	stopped, err := s.transitions.Store.Update(finalizeCtx, machine.ID, func(current *domain.Machine) error {
		if current.Restart == nil || current.Runtime == nil || current.Runtime.Generation != generation ||
			current.Runtime.Phase != domain.RuntimeCleaning {
			return stateRace("continue restart", current, "the cleaning runtime generation and durable restart intent")
		}
		current.State = domain.MachineStopped
		current.Runtime = nil
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
	if err != nil {
		observed, observeErr := s.transitions.Store.Resolve(finalizeCtx, machine.ID)
		if observeErr == nil && observed.Restart != nil && observed.State == domain.MachineStopped && observed.Runtime == nil {
			return observed, shutdownErr
		}
		return domain.Machine{}, diagnostic.WithRelated(err, observeErr, shutdownErr)
	}
	if shutdownErr != nil {
		return domain.Machine{}, shutdownErr
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		return domain.Machine{}, ctxErr
	}
	return stopped, nil
}

func (s MachineService) resumeRestartStart(ctx context.Context, machine domain.Machine) (domain.Machine, error) {
	if machine.Runtime != nil {
		recovered, complete, err := s.recoverRestartRuntime(ctx, machine)
		if err != nil || complete {
			return recovered, err
		}
		machine = recovered
	}
	change, err := s.transitions.prepareStart(ctx, machine.ID, backend.StartOptions{Accelerator: machine.Restart.Accelerator})
	if err != nil {
		return domain.Machine{}, err
	}
	change.operation = operationRestart
	return s.transitions.execute(ctx, change)
}

func (s MachineService) recoverRestartRuntime(ctx context.Context, machine domain.Machine) (domain.Machine, bool, error) {
	if machine.MediaBootAttempt != nil && machine.MediaBootAttempt.Generation == machine.Runtime.Generation &&
		machine.MediaBootAttempt.State == domain.MediaBootUncertain {
		return domain.Machine{}, false, bootselection.Uncertain(machine)
	}
	observer, ok := s.transitions.Backend.(interface {
		RuntimeIdentity(context.Context, domain.Machine) (domain.ProcessIdentity, bool, error)
	})
	if !ok {
		return domain.Machine{}, false, &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "restarting machine runtime cannot be inspected",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
			Hint:   "retry with a runtime provider that supports process identity inspection",
		}
	}
	identity, alive, err := observer.RuntimeIdentity(ctx, machine)
	if err != nil {
		return domain.Machine{}, false, err
	}
	if alive && identity.Complete() && machine.Restart.MediaBoot != nil {
		// The reservation is still present, so guest execution was never
		// granted. Remove the paused replacement before retrying this intent.
		paused := machine
		paused.Runtime = cloneRuntime(machine.Runtime)
		paused.Runtime.PID, paused.Runtime.ProcessStartTime, paused.Runtime.HostBootID = identity.PID, identity.StartTime, identity.HostBootID
		if err := s.transitions.Backend.Kill(ctx, paused); err != nil {
			return domain.Machine{}, false, err
		}
		alive = false
	}
	if alive {
		if !identity.Complete() {
			return domain.Machine{}, false, &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "restarting machine runtime has an incomplete process identity",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: machine.Runtime.Generation}},
				Hint:   "inspect the replacement runtime before retrying reconciliation",
			}
		}
		generation := machine.Runtime.Generation
		running, updateErr := s.transitions.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
			if current.State != domain.MachineStopped || current.Restart == nil || current.Runtime == nil ||
				current.Runtime.Generation != generation {
				return stateRace("finish restart", current, "the observed replacement runtime generation")
			}
			current.Runtime = cloneRuntime(current.Runtime)
			current.Runtime.Phase = domain.RuntimeRunning
			current.Runtime.PID = identity.PID
			current.Runtime.ProcessStartTime = identity.StartTime
			current.Runtime.HostBootID = identity.HostBootID
			if current.Runtime.BootID == "" {
				current.Runtime.BootID = "recovered-" + generation
			}
			current.Runtime.StartedAt = s.transitions.now().UTC()
			current.State = domain.MachineRunning
			current.Restart = nil
			current.ReadinessObservation = nil
			current.HealthObservation = nil
			return nil
		})
		if updateErr == nil {
			return running, true, nil
		}
		observed, observeErr := s.transitions.Store.Resolve(context.WithoutCancel(ctx), machine.ID)
		if observeErr == nil && observed.Restart == nil && observed.State == domain.MachineRunning &&
			observed.Runtime != nil && observed.Runtime.Generation == generation {
			return observed, true, nil
		}
		return domain.Machine{}, false, diagnostic.WithRelated(updateErr, observeErr)
	}
	if launchObserver, ok := s.transitions.Backend.(interface {
		RuntimeLaunchPresent(context.Context, domain.Machine) (bool, error)
	}); ok {
		present, launchErr := launchObserver.RuntimeLaunchPresent(ctx, machine)
		if launchErr != nil {
			return domain.Machine{}, false, launchErr
		}
		if present {
			return domain.Machine{}, false, &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "restarting machine runtime is still launching",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: machine.Runtime.Generation}},
				Hint:   "retry machine reconciliation after the replacement publishes its process identity",
			}
		}
	}
	if s.transitions.Network != nil {
		if err := s.transitions.Network.Release(ctx, runtimeAttachment(machine.Runtime)); err != nil {
			return domain.Machine{}, false, err
		}
	}
	generation := machine.Runtime.Generation
	cleared, err := s.transitions.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.State != domain.MachineStopped || current.Restart == nil || current.Runtime == nil ||
			current.Runtime.Generation != generation {
			return stateRace("retry restart", current, "the inactive replacement runtime generation")
		}
		current.Runtime = nil
		return nil
	})
	if err == nil {
		return cleared, false, nil
	}
	observed, observeErr := s.transitions.Store.Resolve(context.WithoutCancel(ctx), machine.ID)
	if observeErr == nil && observed.Restart != nil && observed.State == domain.MachineStopped && observed.Runtime == nil {
		return observed, false, nil
	}
	return domain.Machine{}, false, diagnostic.WithRelated(err, observeErr)
}

// Kill forcibly stops a machine through the machine-specific lifecycle
// capability without expanding a cross-resource service interface.
func (s MachineService) Kill(ctx context.Context, target string) (domain.Machine, error) {
	return s.withMachineControl(ctx, target, true, func(ctx context.Context, machineID string) (domain.Machine, error) {
		machine, err := s.transitions.Store.Resolve(ctx, machineID)
		if err != nil {
			return domain.Machine{}, err
		}
		if machine.Restart != nil {
			machine, err = s.clearRestartIntent(ctx, machineID, false)
			if err != nil {
				return domain.Machine{}, err
			}
			if machine.State == domain.MachineStopped && machine.Runtime == nil {
				return machine, nil
			}
		}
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

func withExistingMachineReconciliationClaim(ctx context.Context, store MachineServiceStore, target string, operation func(string) (domain.Machine, error)) (_ domain.Machine, returnErr error) {
	if store == nil {
		return operation(target)
	}
	machine, err := store.Resolve(ctx, target)
	if err != nil {
		return domain.Machine{}, err
	}
	tryClaimer, ok := store.(machineOperationTryClaimer)
	if !ok {
		return withMachineOperationClaim(ctx, store, machine.ID, operation)
	}
	release, acquired, err := tryClaimer.TryClaimMachineOperation(ctx, machine.ID)
	if err != nil {
		return domain.Machine{}, err
	}
	if !acquired {
		logging.Debug(ctx, "machine restart reconciliation skipped active operation", "machine_id", machine.ID)
		return machine, nil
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
	return operation(machine.ID)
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
