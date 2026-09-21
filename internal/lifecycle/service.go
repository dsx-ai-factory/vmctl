// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"time"

	"github.com/nvidia-dev/vmctl/internal/acceleration"
	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/bootselection"
	"github.com/nvidia-dev/vmctl/internal/devicefs"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/invocation"
	"github.com/nvidia-dev/vmctl/internal/lifecyclewire"
	"github.com/nvidia-dev/vmctl/internal/logging"
	"github.com/nvidia-dev/vmctl/internal/network"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

var (
	ErrInvalidState             = errors.New("invalid machine state")
	ErrRuntimeStateDisagreement = errors.New("machine runtime and saved state may disagree")
)

type appliedTransitionContextCause struct {
	cause error
}

func (e *appliedTransitionContextCause) Error() string { return e.cause.Error() }
func (e *appliedTransitionContextCause) Unwrap() error { return e.cause }

// IsAppliedTransitionContextError reports whether the primary error says a
// lifecycle transition was durably applied after its operation context ended.
// Related cleanup failures make the error unsafe to treat as success.
func IsAppliedTransitionContextError(err error) bool {
	primary := diagnostic.Primary(err)
	if primary == nil || len(primary.Related) != 0 {
		return false
	}
	var applied *appliedTransitionContextCause
	return errors.As(primary.Cause, &applied)
}

type transitionService struct {
	StateDirectory string
	Store          MachineStore
	Backend        backend.VM
	Network        network.Manager
	Config         vmdconfig.VMDConfig
	Now            func() time.Time
	BeforeStart    func(context.Context, domain.Machine) error
}

func (s transitionService) config() vmdconfig.VMDConfig {
	if s.Config == (vmdconfig.VMDConfig{}) {
		return vmdconfig.Default()
	}
	return s.Config
}

func (s transitionService) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s transitionService) executeStart(ctx context.Context, change transitionChange, machine domain.Machine) (domain.Machine, error) {
	logging.Debug(ctx, "machine runtime start transition entered", runtimeLogArguments(machine)...)
	if s.BeforeStart != nil {
		if err := s.BeforeStart(ctx, machine); err != nil {
			return domain.Machine{}, err
		}
	}
	change.startOptions.DeviceFilesystems = nil
	change.startOptions.DeviceLifecycleSockets = make(map[string]string)
	for _, attached := range machine.Devices {
		if !attached.Descriptor.Filesystem && len(attached.Lifecycle) == 0 {
			continue
		}
		directory, err := devicefs.Path(s.StateDirectory, attached.DeviceID)
		if err != nil {
			return domain.Machine{}, err
		}
		if len(attached.Lifecycle) != 0 {
			change.startOptions.DeviceLifecycleSockets[attached.DeviceID] = lifecyclewire.Socket(s.StateDirectory, attached.DeviceID)
		}
		if !attached.Descriptor.Filesystem {
			continue
		}
		if change.startOptions.DeviceFilesystems == nil {
			change.startOptions.DeviceFilesystems = make(map[string]string)
		}
		change.startOptions.DeviceFilesystems[attached.DeviceID] = directory
	}
	bootOnceNetwork := machine.PendingBootOnceNetwork
	mediaBoot := machine.PendingMediaBoot
	if change.operation == operationRestart {
		if machine.Restart == nil {
			return domain.Machine{}, stateRace("restart", &machine, "a durable restart intent")
		}
		bootOnceNetwork = machine.Restart.BootOnceNetwork
		mediaBoot = machine.Restart.MediaBoot
	}
	launchMachine := machine
	launchMachine.PendingBootOnceNetwork = bootOnceNetwork
	launchMachine.PendingMediaBoot = mediaBoot
	if mediaBoot != nil {
		if err := bootselection.ValidateMedia(launchMachine, *mediaBoot); err != nil {
			return domain.Machine{}, err
		}
		if _, ok := s.Backend.(backend.BootGatedStarter); !ok {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "media boot requires a durable execution gate"}
		}
	}
	var attachment domain.NetworkAttachment
	if change.prepareNetwork {
		var err error
		attachment, err = s.Network.Prepare(ctx, launchMachine)
		if err != nil {
			return domain.Machine{}, err
		}
	}
	pendingRuntime, err := s.preparePendingRuntime(ctx, launchMachine, attachment, change.startOptions)
	if err != nil {
		return domain.Machine{}, s.releaseFailedStartNetwork(ctx, machine, attachment, change.prepareNetwork, err)
	}
	if pendingRuntime != nil {
		pending, saveErr := s.savePendingRuntime(ctx, change, machine, pendingRuntime)
		if saveErr != nil {
			return domain.Machine{}, s.releaseFailedStartNetwork(ctx, machine, attachment, change.prepareNetwork, saveErr)
		}
		machine = pending
		logging.Debug(ctx, "pending machine runtime state saved", runtimeLogArguments(machine)...)
		launching, launchSaveErr := s.markPendingRuntimeLaunching(ctx, change, machine, pendingRuntime)
		if launchSaveErr != nil {
			cleanupCtx, cancelCleanup := s.startCleanupContext(ctx)
			defer cancelCleanup()
			return domain.Machine{}, s.finishPendingStartCleanup(cleanupCtx, machine, attachment, change.prepareNetwork, pendingRuntime, launchSaveErr, nil)
		}
		machine = launching
		pendingRuntime = cloneRuntime(launching.Runtime)
	}
	launchMachine = machine
	launchMachine.PendingBootOnceNetwork = bootOnceNetwork
	launchMachine.PendingMediaBoot = mediaBoot
	launchCtx, cancelLaunch := context.WithCancelCause(ctx)
	launchTimer := time.AfterFunc(s.config().RuntimeLaunchTimeout, func() {
		cancelLaunch(context.DeadlineExceeded)
	})
	runtime, err := action.DoValue(launchCtx, "launch machine runtime", func() (*domain.Runtime, error) {
		if mediaBoot != nil {
			return s.Backend.(backend.BootGatedStarter).StartWithBootGate(launchCtx, launchMachine, attachment, change.startOptions, func(commitCtx context.Context) error {
				return s.commitMediaBootAttempt(commitCtx, machine, change, *mediaBoot)
			})
		}
		return s.Backend.Start(launchCtx, launchMachine, attachment, change.startOptions)
	})
	launched := machine
	launched.Runtime = runtime
	logging.Debug(ctx, "machine runtime launch returned", runtimeLogArguments(launched)...)
	if normalizeErr := normalizeRuntimeAccelerator(machine.Name, runtime, change.startOptions.Accelerator); normalizeErr != nil {
		if err == nil {
			err = normalizeErr
		} else {
			err = diagnostic.WithRelated(err, normalizeErr)
		}
	}
	launchTimer.Stop()
	err = s.phaseTimeout(ctx, launchCtx, machine.Name, "runtime launch", s.config().RuntimeLaunchTimeout, err)
	if err != nil {
		cancelLaunch(context.Canceled)
		if mediaBoot != nil {
			observed, observeErr := s.Store.Resolve(context.WithoutCancel(ctx), machine.ID)
			if observeErr != nil {
				return domain.Machine{}, diagnostic.WithRelated(err, observeErr)
			}
			if observed.MediaBootAttempt != nil && machine.Runtime != nil && observed.MediaBootAttempt.Generation == machine.Runtime.Generation {
				return domain.Machine{}, diagnostic.WithRelated(bootselection.Uncertain(observed), err)
			}
		}
		if change.operation == operationRestart {
			// The pending locator and restart intent are the recovery record. Do
			// not compensate an ambiguous replacement launch by killing it.
			return domain.Machine{}, err
		}
		if pendingRuntime == nil {
			return domain.Machine{}, s.releaseFailedStartNetwork(ctx, machine, attachment, change.prepareNetwork, err)
		}
		return domain.Machine{}, s.cleanupFailedPendingStart(ctx, machine, attachment, change.prepareNetwork, pendingRuntime, runtime, err)
	}
	if pendingRuntime != nil && !runtimeMatchesPreparation(pendingRuntime, runtime) {
		mismatch := invalidMachineOperation(transitionChange{operation: operationStart, target: transitionTarget{MachineID: machine.ID}})
		if change.operation == operationRestart {
			return domain.Machine{}, mismatch
		}
		return domain.Machine{}, s.cleanupFailedPendingStart(ctx, machine, attachment, change.prepareNetwork, pendingRuntime, runtime, mismatch)
	}
	runtime.StartedAt = s.now().UTC()

	running, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.State != change.target.CurrentState {
			return stateRace("start", current, string(change.target.CurrentState))
		}
		if pendingRuntime != nil && !reflect.DeepEqual(current.Runtime, pendingRuntime) {
			return stateRace("start", current, "the prepared runtime locator")
		}
		runtime.Phase = domain.RuntimeRunning
		current.Runtime = runtime
		current.State = change.target.ResultState
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		if mediaBoot != nil {
			if current.MediaBootAttempt == nil || current.MediaBootAttempt.Generation != runtime.Generation {
				return stateRace("finish media boot", current, "the committed media boot attempt")
			}
			attempt := *current.MediaBootAttempt
			attempt.State = domain.MediaBootStarted
			current.MediaBootAttempt = &attempt
		}
		if change.operation == operationRestart {
			if current.Restart == nil {
				return stateRace("restart", current, "a durable restart intent")
			}
			current.Restart = nil
		} else {
			current.PendingBootOnceNetwork = false
			current.PendingMediaBoot = nil
		}
		return nil
	})
	if err != nil {
		observed, observeErr := s.Store.Resolve(ctx, machine.ID)
		if observeErr == nil && startStateApplied(observed, change, runtime) {
			return observed, nil
		}
		if mediaBoot != nil {
			return domain.Machine{}, diagnostic.WithRelated(bootselection.Uncertain(machine), err, observeErr)
		}
		if change.operation == operationRestart {
			return domain.Machine{}, &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "restarted machine runtime could not be committed",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: runtime.Generation}},
				Hint:   "retry machine reconciliation to finish the durable restart", Cause: err,
			}
		}
		machine.Runtime = runtime
		machine.State = domain.MachineRunning
		cleanupCtx, cancelCleanup := s.startCleanupContext(ctx)
		defer cancelCleanup()
		stopErr := s.Backend.Kill(cleanupCtx, machine)
		var releaseErr error
		if stopErr == nil && change.prepareNetwork {
			releaseErr = s.Network.Release(cleanupCtx, attachment)
		}
		var clearErr error
		if pendingRuntime != nil && stopErr == nil && releaseErr == nil {
			clearErr = s.clearPendingRuntime(cleanupCtx, machine.ID, pendingRuntime)
		}
		if stopErr == nil && releaseErr == nil && clearErr == nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine start could not be saved", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "recovery", Value: "the machine was stopped and its network was released"}}, Hint: "retry the operation", Cause: err}
		}
		return domain.Machine{}, runtimeDisagreement(machine.Name, "start", "stopped", "running", err, stopErr, releaseErr, clearErr)
	}
	logging.Debug(ctx, "machine runtime start transition committed", runtimeLogArguments(running)...)
	return running, nil
}

func runtimeMatchesPreparation(prepared, runtime *domain.Runtime) bool {
	if prepared == nil || runtime == nil {
		return false
	}
	observed := cloneRuntime(runtime)
	observed.Phase = prepared.Phase
	observed.PID = 0
	observed.ProcessStartTime = 0
	observed.HostBootID = ""
	for index := range observed.NICs {
		observed.NICs[index].Phase = domain.RuntimeNICPrepared
	}
	return reflect.DeepEqual(prepared, observed)
}

func (s transitionService) preparePendingRuntime(ctx context.Context, machine domain.Machine, attachment domain.NetworkAttachment, options backend.StartOptions) (*domain.Runtime, error) {
	preparer, ok := s.Backend.(backend.StartPreparer)
	if !ok {
		return nil, nil
	}
	runtime, err := preparer.PrepareStart(ctx, machine, attachment, options)
	if err != nil {
		return nil, err
	}
	if runtime == nil || runtime.PIDFile == "" || runtime.QMPPath == "" {
		return nil, invalidMachineOperation(transitionChange{operation: operationStart, target: transitionTarget{MachineID: machine.ID}})
	}
	if runtime.Generation == "" || runtime.Phase != domain.RuntimePrepared {
		return nil, invalidMachineOperation(transitionChange{operation: operationStart, target: transitionTarget{MachineID: machine.ID}})
	}
	planned := machine
	planned.Runtime = runtime
	logging.Debug(ctx, "pending machine runtime PID path prepared", runtimeLogArguments(planned)...)
	if err := normalizeRuntimeAccelerator(machine.Name, runtime, options.Accelerator); err != nil {
		return nil, err
	}
	return runtime, nil
}

func normalizeRuntimeAccelerator(machine string, runtime *domain.Runtime, fallback acceleration.Policy) error {
	if runtime == nil {
		return nil
	}
	value := runtime.Accelerator
	if value == "" {
		value = fallback
	}
	policy, err := acceleration.Parse(string(value))
	if err != nil {
		return &diagnostic.Error{
			Code: diagnostic.CodeInternal, Summary: "machine runtime reported an invalid accelerator policy",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine}, {Label: "reported accelerator", Value: string(value)}},
			Cause:  err,
		}
	}
	runtime.Accelerator = policy
	return nil
}

func (s transitionService) savePendingRuntime(ctx context.Context, change transitionChange, machine domain.Machine, runtime *domain.Runtime) (domain.Machine, error) {
	pending, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.State != change.target.CurrentState || current.Runtime != nil {
			return stateRace("start", current, string(change.target.CurrentState)+" without a prepared runtime")
		}
		current.Runtime = cloneRuntime(runtime)
		return nil
	})
	if err == nil {
		return pending, nil
	}
	observed, observeErr := s.Store.Resolve(ctx, machine.ID)
	if observeErr == nil && observed.State == change.target.CurrentState && reflect.DeepEqual(observed.Runtime, runtime) {
		return observed, nil
	}
	return domain.Machine{}, diagnostic.WithRelated(err, observeErr)
}

func (s transitionService) markPendingRuntimeLaunching(ctx context.Context, change transitionChange, machine domain.Machine, expected *domain.Runtime) (domain.Machine, error) {
	launching, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.State != change.target.CurrentState || !reflect.DeepEqual(current.Runtime, expected) {
			return stateRace("start", current, "the prepared runtime generation")
		}
		current.Runtime = cloneRuntime(expected)
		current.Runtime.Phase = domain.RuntimeLaunching
		return nil
	})
	if err == nil {
		return launching, nil
	}
	observed, observeErr := s.Store.Resolve(ctx, machine.ID)
	if observeErr == nil && observed.State == change.target.CurrentState && observed.Runtime != nil &&
		observed.Runtime.Generation == expected.Generation && observed.Runtime.Phase == domain.RuntimeLaunching {
		return observed, nil
	}
	return domain.Machine{}, diagnostic.WithRelated(err, observeErr)
}

func (s transitionService) cleanupFailedPendingStart(ctx context.Context, machine domain.Machine, attachment domain.NetworkAttachment, prepareNetwork bool, prepared, returned *domain.Runtime, primary error) error {
	cleanupCtx, cancelCleanup := s.startCleanupContext(ctx)
	defer cancelCleanup()
	if returned == nil {
		pending := machine
		pending.Runtime = prepared
		observer, ok := s.Backend.(interface {
			Alive(context.Context, domain.Machine) (bool, error)
		})
		if !ok {
			return runtimeDisagreement(machine.Name, "start", "stopped with a prepared runtime", "possibly running", primary)
		}
		alive, observeErr := observer.Alive(cleanupCtx, pending)
		if observeErr != nil {
			return runtimeDisagreement(machine.Name, "start", "stopped with a prepared runtime", "possibly running", primary, observeErr)
		}
		if !alive {
			launchObserver, ok := s.Backend.(interface {
				RuntimeLaunchPresent(context.Context, domain.Machine) (bool, error)
			})
			if ok {
				launchPresent, launchErr := launchObserver.RuntimeLaunchPresent(cleanupCtx, pending)
				if launchErr != nil {
					return runtimeDisagreement(machine.Name, "start", "stopped with a prepared runtime", "possibly launching", primary, launchErr)
				}
				if launchPresent {
					return runtimeDisagreement(machine.Name, "start", "stopped with a prepared runtime", "launching", primary)
				}
			}
			return s.finishPendingStartCleanup(cleanupCtx, machine, attachment, prepareNetwork, prepared, primary, nil)
		}
		identityObserver, ok := s.Backend.(interface {
			RuntimeIdentity(context.Context, domain.Machine) (domain.ProcessIdentity, bool, error)
		})
		if !ok {
			return runtimeDisagreement(machine.Name, "start", "stopped with a prepared runtime", "running", primary)
		}
		identity, stillAlive, identityErr := identityObserver.RuntimeIdentity(cleanupCtx, pending)
		if identityErr != nil {
			return runtimeDisagreement(machine.Name, "start", "stopped with a prepared runtime", "possibly running", primary, identityErr)
		}
		if !stillAlive {
			return s.finishPendingStartCleanup(cleanupCtx, machine, attachment, prepareNetwork, prepared, primary, nil)
		}
		if !identity.Complete() {
			return runtimeDisagreement(machine.Name, "start", "stopped with a prepared runtime", "running with incomplete process identity", primary)
		}
		returned = cloneRuntime(prepared)
		returned.Phase = domain.RuntimeRunning
		returned.PID = identity.PID
		returned.ProcessStartTime = identity.StartTime
		returned.HostBootID = identity.HostBootID
	}
	running := machine
	running.State = domain.MachineRunning
	running.Runtime = returned
	killErr := s.Backend.Kill(cleanupCtx, running)
	return s.finishPendingStartCleanup(cleanupCtx, machine, attachment, prepareNetwork, prepared, primary, killErr)
}

func (s transitionService) finishPendingStartCleanup(ctx context.Context, machine domain.Machine, attachment domain.NetworkAttachment, prepareNetwork bool, prepared *domain.Runtime, primary, killErr error) error {
	var releaseErr error
	if killErr == nil && prepareNetwork {
		releaseErr = s.Network.Release(ctx, attachment)
	}
	var clearErr error
	if killErr == nil && releaseErr == nil {
		clearErr = s.clearPendingRuntime(ctx, machine.ID, prepared)
	}
	if killErr == nil && releaseErr == nil && clearErr == nil {
		return primary
	}
	return runtimeDisagreement(machine.Name, "start", "stopped with a prepared runtime", "running", primary, killErr, releaseErr, clearErr)
}

func (s transitionService) clearPendingRuntime(ctx context.Context, machineID string, expected *domain.Runtime) error {
	_, err := s.Store.Update(ctx, machineID, func(current *domain.Machine) error {
		if current.State != domain.MachineStopped || !reflect.DeepEqual(current.Runtime, expected) {
			return stateRace("clean up failed start", current, "stopped with the prepared runtime")
		}
		current.Runtime = nil
		return nil
	})
	if err == nil {
		return nil
	}
	observed, observeErr := s.Store.Resolve(ctx, machineID)
	if observeErr == nil && observed.State == domain.MachineStopped && observed.Runtime == nil {
		return nil
	}
	return diagnostic.WithRelated(err, observeErr)
}

func (s transitionService) releaseFailedStartNetwork(ctx context.Context, machine domain.Machine, attachment domain.NetworkAttachment, prepared bool, primary error) error {
	if !prepared {
		return primary
	}
	cleanupCtx, cancelCleanup := s.startCleanupContext(ctx)
	defer cancelCleanup()
	releaseErr := s.Network.Release(cleanupCtx, attachment)
	if releaseErr == nil {
		return primary
	}
	return runtimeDisagreement(machine.Name, "start", "stopped", "partially prepared", primary, releaseErr)
}

func (s transitionService) startCleanupContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), s.config().CleanupTimeout)
}

func (s transitionService) transitionFinalizationContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), s.config().FinalizationTimeout)
}

func startStateApplied(machine domain.Machine, change transitionChange, runtime *domain.Runtime) bool {
	if machine.State != change.target.ResultState || machine.Runtime == nil || runtime == nil {
		return false
	}
	return machine.Runtime.Generation == runtime.Generation &&
		machine.Runtime.BootID == runtime.BootID && machine.Runtime.QMPPath == runtime.QMPPath
}

func (s transitionService) executeStop(ctx context.Context, change transitionChange, machine domain.Machine) (domain.Machine, error) {
	logging.Debug(ctx, "graceful machine runtime stop transition entered", runtimeLogArguments(machine)...)
	var err error
	machine, err = s.markRuntimeCleaning(ctx, change, machine)
	if err != nil {
		return domain.Machine{}, err
	}
	resumed := false
	if change.resumeBeforeStop {
		if err := s.Backend.Unfreeze(ctx, machine); err != nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "machine could not be resumed before stopping", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "current state", Value: string(machine.State)}, {Label: "required transition", Value: "frozen to running"}}, Hint: "retry unfreezing the machine before stopping it", Cause: err}
		}
		resumed = true
	}
	stopCtx, cancelStop := context.WithTimeout(ctx, s.config().GracefulShutdownTimeout)
	stopErr := s.Backend.Stop(stopCtx, machine)
	cancelStop()
	if err := s.phaseTimeout(ctx, stopCtx, machine.Name, "graceful shutdown", s.config().GracefulShutdownTimeout, stopErr); err != nil {
		if errors.Is(context.Cause(ctx), invocation.ErrClientDisconnected) || errors.Is(context.Cause(ctx), invocation.ErrOperationPreempted) {
			finalizeCtx, cancelFinalize := s.transitionFinalizationContext(ctx)
			defer cancelFinalize()
			_, finalizeErr := s.relinquishShutdown(finalizeCtx, machine, resumed)
			return domain.Machine{}, diagnostic.WithRelated(err, finalizeErr)
		}
		if resumed {
			return domain.Machine{}, runtimeDisagreement(machine.Name, "stop", "frozen", "running", err)
		}
		return domain.Machine{}, err
	}
	logging.Debug(ctx, "graceful machine runtime process stop completed", runtimeLogArguments(machine)...)
	finalizeCtx, cancelFinalize := s.transitionFinalizationContext(ctx)
	defer cancelFinalize()
	if change.releaseNetwork && machine.Runtime != nil {
		attachment := runtimeAttachment(machine.Runtime)
		if err := s.Network.Release(finalizeCtx, attachment); err != nil {
			finalizeErr := &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine stopped but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}, {Label: "cleanup failure", Value: "machine networking"}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its state", machine.Name), Cause: err}
			return domain.Machine{}, withContextError(finalizeErr, ctx)
		}
	}
	updated, err := s.Store.Update(finalizeCtx, machine.ID, func(current *domain.Machine) error {
		if current.State != change.target.CurrentState {
			return stateRace("stop", current, string(change.target.CurrentState))
		}
		current.State = change.target.ResultState
		current.Runtime = nil
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
	if err != nil {
		observed, observeErr := s.Store.Resolve(finalizeCtx, machine.ID)
		if observeErr == nil && transitionStateApplied(observed, change) {
			return observed, completedTransitionContextError(ctx, change, machine)
		}
		finalizeErr := &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine stopped but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its state", machine.Name), Cause: diagnostic.WithRelated(err, observeErr)}
		return domain.Machine{}, withContextError(finalizeErr, ctx)
	}
	logging.Debug(ctx, "graceful machine runtime stop state committed", runtimeLogArguments(updated)...)
	return updated, completedTransitionContextError(ctx, change, machine)
}

func completedTransitionContextError(ctx context.Context, change transitionChange, machine domain.Machine) error {
	ctxErr := ctx.Err()
	if ctxErr == nil {
		return nil
	}

	code := diagnostic.CodeUnavailable
	timing := "was canceled"
	if errors.Is(ctxErr, context.DeadlineExceeded) {
		code = diagnostic.CodeTimeout
		timing = "timed out"
	}

	summary := "machine transition completed after the operation " + timing
	hint := "inspect the machine before issuing another lifecycle operation"
	switch change.operation {
	case operationStop, operationKill:
		summary = "machine stopped after the operation " + timing
		hint = fmt.Sprintf("run 'vm start %s' if the machine should be running", machine.Name)
	case operationFreeze:
		summary = "machine froze after the operation " + timing
		hint = fmt.Sprintf("run 'vm unpause %s' if the machine should be running", machine.Name)
	case operationUnfreeze:
		summary = "machine resumed after the operation " + timing
		hint = fmt.Sprintf("run 'vm pause %s' if the machine should remain paused", machine.Name)
	}

	return &diagnostic.Error{
		Code: code, Summary: summary,
		Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(change.target.ResultState)}},
		Hint:   hint, Cause: &appliedTransitionContextCause{cause: ctxErr},
	}
}

func withContextError(err error, ctx context.Context) error {
	if ctxErr := ctx.Err(); ctxErr != nil {
		return diagnostic.WithRelated(err, ctxErr)
	}
	return err
}

func (s transitionService) executeKill(ctx context.Context, change transitionChange, machine domain.Machine) (domain.Machine, error) {
	logging.Debug(ctx, "forced machine runtime stop transition entered", runtimeLogArguments(machine)...)
	var err error
	machine, err = s.markRuntimeCleaning(ctx, change, machine)
	if err != nil {
		return domain.Machine{}, err
	}
	killCtx, cancelKill := context.WithTimeout(ctx, s.config().ForcedShutdownTimeout)
	killErr := s.Backend.Kill(killCtx, machine)
	cancelKill()
	if err := s.phaseTimeout(ctx, killCtx, machine.Name, "forced shutdown", s.config().ForcedShutdownTimeout, killErr); err != nil {
		return domain.Machine{}, err
	}
	logging.Debug(ctx, "forced machine runtime process stop completed", runtimeLogArguments(machine)...)
	finalizeCtx, cancelFinalize := s.transitionFinalizationContext(ctx)
	defer cancelFinalize()
	if change.releaseNetwork && machine.Runtime != nil {
		attachment := runtimeAttachment(machine.Runtime)
		if err := s.Network.Release(finalizeCtx, attachment); err != nil {
			finalizeErr := &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine stopped but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}, {Label: "cleanup failure", Value: "machine networking"}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its state", machine.Name), Cause: err}
			return domain.Machine{}, withContextError(finalizeErr, ctx)
		}
	}
	updated, err := s.Store.Update(finalizeCtx, machine.ID, func(current *domain.Machine) error {
		if current.State != change.target.CurrentState {
			return stateRace("force stop", current, string(change.target.CurrentState))
		}
		current.State = change.target.ResultState
		current.Runtime = nil
		current.ReadinessObservation = nil
		current.HealthObservation = nil
		return nil
	})
	if err != nil {
		observed, observeErr := s.Store.Resolve(finalizeCtx, machine.ID)
		if observeErr == nil && transitionStateApplied(observed, change) {
			return observed, completedTransitionContextError(ctx, change, machine)
		}
		finalizeErr := &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "machine stopped but its saved state could not be updated", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "saved state", Value: string(machine.State)}, {Label: "observed runtime state", Value: "stopped"}}, Hint: fmt.Sprintf("run 'vm inspect %s' to reconcile its state", machine.Name), Cause: diagnostic.WithRelated(err, observeErr)}
		return domain.Machine{}, withContextError(finalizeErr, ctx)
	}
	logging.Debug(ctx, "forced machine runtime stop state committed", runtimeLogArguments(updated)...)
	return updated, completedTransitionContextError(ctx, change, machine)
}

func (s transitionService) markRuntimeCleaning(ctx context.Context, change transitionChange, machine domain.Machine) (domain.Machine, error) {
	if machine.Runtime == nil {
		return domain.Machine{}, invalidMachineOperation(change)
	}
	if machine.Runtime.Phase == domain.RuntimeCleaning {
		return machine, nil
	}
	updated, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.State != change.target.CurrentState || current.Runtime == nil ||
			current.Runtime.Generation != machine.Runtime.Generation {
			return stateRace(operationLabel(change.operation), current, "the selected runtime generation")
		}
		current.Runtime = cloneRuntime(current.Runtime)
		current.Runtime.Phase = domain.RuntimeCleaning
		return nil
	})
	if err == nil {
		return updated, nil
	}
	observed, observeErr := s.Store.Resolve(ctx, machine.ID)
	if observeErr == nil && observed.Runtime != nil && observed.Runtime.Generation == machine.Runtime.Generation && observed.Runtime.Phase == domain.RuntimeCleaning {
		return observed, nil
	}
	return domain.Machine{}, diagnostic.WithRelated(err, observeErr)
}

func runtimeLogArguments(machine domain.Machine) []any {
	arguments := []any{"machine", machine.Name, "machine_id", machine.ID, "saved_state", machine.State}
	if machine.Runtime == nil {
		return append(arguments, "runtime_present", false)
	}
	arguments = append(arguments, "runtime_present", true, "runtime_generation", machine.Runtime.Generation, "runtime_phase", machine.Runtime.Phase, "pid_file", machine.Runtime.PIDFile)
	return append(arguments, logging.ProcessIdentity("runtime", machine.Runtime.PID, machine.Runtime.ProcessStartTime, machine.Runtime.HostBootID)...)
}

func runtimeAttachment(runtime *domain.Runtime) domain.NetworkAttachment {
	attachment := domain.NetworkAttachment{NamespacePID: runtime.NamespacePID}
	for _, nic := range runtime.NICs {
		attachment.NICs = append(attachment.NICs, domain.NICAttachment{NetworkID: nic.NetworkID, Tap: nic.Tap, NamespacePID: nic.NamespacePID})
	}
	return attachment
}

func (s transitionService) executeFreeze(ctx context.Context, change transitionChange, machine domain.Machine) (domain.Machine, error) {
	controlCtx, cancelControl := context.WithTimeout(ctx, s.config().RuntimeControlTimeout)
	controlErr := s.Backend.Freeze(controlCtx, machine)
	cancelControl()
	if err := s.phaseTimeout(ctx, controlCtx, machine.Name, "runtime control", s.config().RuntimeControlTimeout, controlErr); err != nil {
		return domain.Machine{}, err
	}
	finalizeCtx, cancelFinalize := s.transitionFinalizationContext(ctx)
	defer cancelFinalize()
	updated, err := s.Store.Update(finalizeCtx, machine.ID, func(current *domain.Machine) error {
		if current.State != change.target.CurrentState {
			return stateRace("freeze", current, string(change.target.CurrentState))
		}
		current.State = change.target.ResultState
		return nil
	})
	if err != nil {
		observed, observeErr := s.Store.Resolve(finalizeCtx, machine.ID)
		if observeErr == nil && transitionStateApplied(observed, change) {
			return observed, completedTransitionContextError(ctx, change, machine)
		}
		finalizeErr := runtimeDisagreement(machine.Name, "freeze", "running", "frozen", diagnostic.WithRelated(err, observeErr))
		return domain.Machine{}, withContextError(finalizeErr, ctx)
	}
	return updated, completedTransitionContextError(ctx, change, machine)
}

func (s transitionService) executeUnfreeze(ctx context.Context, change transitionChange, machine domain.Machine) (domain.Machine, error) {
	controlCtx, cancelControl := context.WithTimeout(ctx, s.config().RuntimeControlTimeout)
	controlErr := s.Backend.Unfreeze(controlCtx, machine)
	cancelControl()
	if err := s.phaseTimeout(ctx, controlCtx, machine.Name, "runtime control", s.config().RuntimeControlTimeout, controlErr); err != nil {
		return domain.Machine{}, err
	}
	finalizeCtx, cancelFinalize := s.transitionFinalizationContext(ctx)
	defer cancelFinalize()
	updated, err := s.Store.Update(finalizeCtx, machine.ID, func(current *domain.Machine) error {
		if current.State != change.target.CurrentState {
			return stateRace("unfreeze", current, string(change.target.CurrentState))
		}
		current.State = change.target.ResultState
		return nil
	})
	if err != nil {
		observed, observeErr := s.Store.Resolve(finalizeCtx, machine.ID)
		if observeErr == nil && transitionStateApplied(observed, change) {
			return observed, completedTransitionContextError(ctx, change, machine)
		}
		finalizeErr := runtimeDisagreement(machine.Name, "resume", "frozen", "running", diagnostic.WithRelated(err, observeErr))
		return domain.Machine{}, withContextError(finalizeErr, ctx)
	}
	return updated, completedTransitionContextError(ctx, change, machine)
}

func transitionStateApplied(machine domain.Machine, change transitionChange) bool {
	if machine.State != change.target.ResultState {
		return false
	}
	if change.target.ResultState == domain.MachineStopped {
		return machine.Runtime == nil
	}
	return machine.Runtime != nil
}

func (s transitionService) execute(ctx context.Context, change transitionChange) (domain.Machine, error) {
	if !validTransition(change) || (change.prepareNetwork || change.releaseNetwork) && s.Network == nil {
		return domain.Machine{}, invalidMachineOperation(change)
	}
	machine, err := s.Store.Resolve(ctx, change.target.MachineID)
	if err != nil {
		return domain.Machine{}, err
	}
	if machine.State != change.target.CurrentState {
		return domain.Machine{}, stateRace(operationLabel(change.operation), &machine, string(change.target.CurrentState))
	}
	switch change.operation {
	case operationStart, operationRestart:
		return s.executeStart(ctx, change, machine)
	case operationStop:
		return s.executeStop(ctx, change, machine)
	case operationKill:
		return s.executeKill(ctx, change, machine)
	case operationFreeze:
		return s.executeFreeze(ctx, change, machine)
	case operationUnfreeze:
		return s.executeUnfreeze(ctx, change, machine)
	default:
		return domain.Machine{}, invalidMachineOperation(change)
	}
}

func validTransition(change transitionChange) bool {
	if change.target.MachineID == "" || !stateAllowed(change.operation, change.target.CurrentState) {
		return false
	}
	switch change.operation {
	case operationStart, operationRestart, operationUnfreeze:
		return change.target.ResultState == domain.MachineRunning
	case operationStop, operationKill:
		return change.target.ResultState == domain.MachineStopped
	case operationFreeze:
		return change.target.ResultState == domain.MachineFrozen
	default:
		return false
	}
}

func invalidMachineOperation(change transitionChange) error {
	fields := []diagnostic.Field{}
	if change.operation != "" {
		fields = append(fields, diagnostic.Field{Label: "operation", Value: string(change.operation)})
	}
	return &diagnostic.Error{
		Code: diagnostic.CodeInternal, Summary: "machine lifecycle operation is unavailable",
		Fields: fields,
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
			hint = fmt.Sprintf("run 'vm unpause %s' instead", machine.Name)
		}
	case "stop":
		summaryOperation = "stopped"
	case "restart":
		summaryOperation = "restarted"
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
