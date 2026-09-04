// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	gort "runtime"
	"strconv"
	"strings"
	"time"

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/logging"
	runtimeprocess "github.com/nvidia-dev/vmctl/internal/reconcile/process"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
)

type Runner interface {
	Run(context.Context, string, []*os.File, ...string) error
}

type Monitor interface {
	Execute(context.Context, string, string) error
	HumanMonitorCommand(context.Context, string, string) (string, error)
}

type BootIndexMonitor interface {
	SetBootIndex(context.Context, string, string, int) error
}

type StatusMonitor interface {
	Status(context.Context, string) (RuntimeState, error)
}

type NICMonitor interface {
	AttachNIC(context.Context, string, NIC) error
}

type NICObservationMonitor interface {
	ObserveNIC(context.Context, string, NIC) (NICObservation, error)
}

type NICBackendMonitor interface {
	RemoveNICBackend(context.Context, string, NIC) error
}

type Process interface {
	Alive(string) (bool, error)
	Wait(context.Context, string) error
}

type Live struct {
	RuntimeDir       string
	HostArchitecture string
	Runner           Runner
	Monitor          Monitor
	Process          Process
	Now              func() time.Time
	Stat             func(string) (os.FileInfo, error)
	ReadFile         func(string) ([]byte, error)
	KVMProbe         func() error
	Warn             func(error)
	InspectProcess   func(string) (runtimeprocess.Identity, bool, error)
	InspectIdentity  func(int) (runtimeprocess.Identity, error)
}

var _ Client = (*Live)(nil)
var _ StartPlanner = (*Live)(nil)

func NewLive(runtimeDir string) *Live {
	identityInspector := runtimeprocess.Live()
	return &Live{
		RuntimeDir: runtimeDir, HostArchitecture: gort.GOARCH,
		Runner: execRunner{}, Monitor: newMonitor(), Process: osProcess{}, Now: time.Now,
		KVMProbe: probeKVM, Warn: warnKVMFallback, InspectProcess: InspectProcess,
		InspectIdentity: identityInspector.Identity,
	}
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, files []*os.File, args ...string) error {
	return subprocess.Run(ctx, subprocess.Spec{Operation: "qemu start", Executable: name, Arguments: args, ExtraFiles: files})
}

func (c *Live) PlanStart(ctx context.Context, request StartRequest) (Runtime, error) {
	if err := ctx.Err(); err != nil {
		return Runtime{}, err
	}
	directoryPath, err := c.plannedMachineRuntimePath(request.ID, request.Generation)
	if err != nil {
		return Runtime{}, err
	}
	runtime := plannedRuntime(request, directoryPath)
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	runtime.BootID = strconv.FormatInt(now().UTC().UnixNano(), 36)
	logging.Debug(ctx, "QEMU runtime PID path planned", "machine", request.Name, "machine_id", request.ID, "pid_file", runtime.PIDFile)
	return runtime, nil
}

func (c *Live) DiscoverRuntimes(ctx context.Context, machineID string) (_ []RuntimeDiscovery, returnErr error) {
	directory, directoryPath, err := c.openExistingMachineRuntimeDirectory(machineID, "")
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	defer func() {
		if closeErr := directory.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, runtimeValidationError(directoryPath, "machine runtime directory cannot be closed", closeErr))
		}
	}()
	type candidate struct {
		generation string
		path       string
	}
	candidates := []candidate{{generation: "legacy", path: directoryPath}}
	entries, err := directory.ReadDir(-1)
	if err != nil {
		return nil, runtimeValidationError(directoryPath, "machine runtime directory cannot be read", err)
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		path := filepath.Join(directoryPath, entry.Name())
		generationDirectory, openErr := openRuntimeDirectoryAt(directory, entry.Name(), path, false)
		if openErr != nil {
			return nil, openErr
		}
		if closeErr := generationDirectory.Close(); closeErr != nil {
			return nil, runtimeValidationError(path, "runtime generation directory cannot be closed", closeErr)
		}
		candidates = append(candidates, candidate{generation: entry.Name(), path: path})
	}
	var discovered []RuntimeDiscovery
	for _, candidate := range candidates {
		runtime := plannedRuntime(StartRequest{ID: machineID, Generation: candidate.generation}, candidate.path)
		identity, alive, inspectErr := c.observeRuntimeProcess(runtime)
		if inspectErr != nil {
			return nil, inspectErr
		}
		runtime.PID = identity.PID
		runtime.ProcessStartTime = identity.StartTime
		runtime.HostBootID = identity.HostBootID
		launchPresent := false
		if !alive {
			launchPresent, inspectErr = FindLaunchProcess(ctx, Target{ID: machineID, Runtime: runtime})
			if inspectErr != nil {
				return nil, inspectErr
			}
		}
		if alive || launchPresent {
			discovered = append(discovered, RuntimeDiscovery{Runtime: runtime, Alive: alive, LaunchPresent: launchPresent})
		}
	}
	return discovered, nil
}

func plannedRuntime(request StartRequest, directoryPath string) Runtime {
	runtime := Runtime{
		Generation:  request.Generation,
		Accelerator: request.Accelerator,
		BootID:      request.BootID,
		PIDFile:     filepath.Join(directoryPath, "qemu.pid"), QMPPath: filepath.Join(directoryPath, "qmp.sock"),
		LogPath: filepath.Join(directoryPath, "qemu.log"), SerialPath: filepath.Join(directoryPath, "serial.log"),
		ConsolePath: filepath.Join(directoryPath, serialSocketName),
	}
	if SupportsNetworkHotplug(request) {
		runtime.NetworkTopologyVersion = NetworkTopologyVersion
		runtime.MaxNICSlots = request.MaxNICSlots
		if runtime.MaxNICSlots == 0 {
			runtime.MaxNICSlots = 8
		}
	}
	if request.GuestAgent {
		runtime.GuestAgentPath = filepath.Join(directoryPath, "guest-agent.sock")
	}
	return runtime
}

func (c *Live) Start(ctx context.Context, request StartRequest) (_ Runtime, returnErr error) {
	type openedRuntimeDirectory struct {
		directory *os.File
		path      string
	}
	opened, err := action.DoValue(ctx, "create QEMU runtime directory", func() (openedRuntimeDirectory, error) {
		directory, path, openErr := c.openMachineRuntimeDirectory(request.ID, request.Generation)
		return openedRuntimeDirectory{directory: directory, path: path}, openErr
	})
	if err != nil {
		if opened.directory != nil {
			err = errors.Join(err, opened.directory.Close())
		}
		return Runtime{}, err
	}
	directory, directoryPath := opened.directory, opened.path
	defer func() {
		if closeErr := directory.Close(); closeErr != nil && returnErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close QEMU runtime directory: %w", closeErr))
		}
		// Once QEMU has started, a directory-descriptor close failure cannot
		// safely turn Start into a failure: callers would tear down state while
		// the VM is already running.
	}()
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	runtime := plannedRuntime(request, directoryPath)
	if runtime.BootID == "" {
		runtime.BootID = strconv.FormatInt(now().UTC().UnixNano(), 36)
	}
	logging.Debug(ctx, "QEMU runtime start prepared", "machine", request.Name, "machine_id", request.ID, "pid_file", runtime.PIDFile, "boot_id", runtime.BootID)
	process := c.Process
	if process == nil {
		process = osProcess{}
	}
	alive, err := process.Alive(runtime.PIDFile)
	if err != nil {
		return Runtime{}, err
	}
	logging.Debug(ctx, "QEMU PID liveness observed before start", "machine", request.Name, "machine_id", request.ID, "pid_file", runtime.PIDFile, "alive", alive)
	hostArchitecture := c.HostArchitecture
	if hostArchitecture == "" {
		hostArchitecture = gort.GOARCH
	}
	if alive {
		if err := c.configureOneShotNetworkBoot(ctx, request, runtime, hostArchitecture); err != nil {
			return Runtime{}, err
		}
		if err := c.captureProcessIdentity(ctx, &runtime); err != nil {
			return runtime, err
		}
		return runtime, nil
	}
	if err := removeStartArtifacts(ctx, directory, directoryPath, request.GuestAgent); err != nil {
		return Runtime{}, err
	}
	kvmAvailable := true
	probeKVMForRequest, requireKVM, err := kvmProbeForRequest(request, hostArchitecture)
	if err != nil {
		return Runtime{}, err
	}
	if probeKVMForRequest {
		probe := c.KVMProbe
		if probe == nil {
			probe = probeKVM
		}
		if probeErr := probe(); probeErr != nil {
			if requireKVM {
				return Runtime{}, &AccelerationError{
					Policy: request.Accelerator, Reason: "KVM device could not be opened", Kind: ErrKVMUnavailable, Cause: probeErr,
				}
			}
			warn := c.Warn
			if warn == nil {
				warn = warnKVMFallback
			}
			warn(probeErr)
			kvmAvailable = false
		}
	}
	executable, arguments, err := commandForHostKVM(request, runtime, hostArchitecture, kvmAvailable)
	if err != nil {
		return Runtime{}, err
	}
	files := make([]*os.File, 0, len(request.NICs))
	for _, nic := range request.NICs {
		if nic.File != nil {
			files = append(files, nic.File)
		}
	}
	runner := c.Runner
	if runner == nil {
		runner = execRunner{}
	}
	run := func() error {
		logging.Debug(ctx, "QEMU process launch requested", "machine", request.Name, "machine_id", request.ID, "pid_file", runtime.PIDFile)
		return action.Do(ctx, DescribeOperation(OperationStart), func() error {
			return runner.Run(ctx, executable, files, arguments...)
		})
	}
	runWithFallback := func() error {
		runErr := run()
		if runErr == nil {
			return nil
		}
		alive, observeErr := process.Alive(runtime.PIDFile)
		if observeErr != nil {
			return errors.Join(runErr, observeErr)
		}
		if alive {
			return nil
		}
		if requireKVM {
			readFile := c.ReadFile
			if readFile == nil {
				readFile = os.ReadFile
			}
			unavailable, inspectErr := shouldFallbackFromKVM(runtime.LogPath, readFile)
			if inspectErr != nil {
				return errors.Join(runErr, inspectErr)
			}
			if unavailable {
				return &AccelerationError{
					Policy: request.Accelerator, Reason: "QEMU could not initialize KVM", Kind: ErrKVMUnavailable, Cause: runErr,
				}
			}
			return runErr
		}
		if !probeKVMForRequest || !kvmAvailable {
			return runErr
		}
		readFile := c.ReadFile
		if readFile == nil {
			readFile = os.ReadFile
		}
		fallback, inspectErr := shouldFallbackFromKVM(runtime.LogPath, readFile)
		if inspectErr != nil {
			return errors.Join(runErr, inspectErr)
		}
		if !fallback {
			return runErr
		}
		if cleanupErr := removeStartArtifacts(ctx, directory, directoryPath, request.GuestAgent); cleanupErr != nil {
			return errors.Join(runErr, cleanupErr)
		}
		fallbackExecutable, fallbackArguments, commandErr := commandForHostKVM(request, runtime, hostArchitecture, false)
		if commandErr != nil {
			return commandErr
		}
		warn := c.Warn
		if warn == nil {
			warn = warnKVMFallback
		}
		warn(fmt.Errorf("%w: %w", ErrKVMInitialization, runErr))
		executable, arguments = fallbackExecutable, fallbackArguments
		fallbackErr := run()
		if fallbackErr == nil {
			return nil
		}
		alive, observeErr = process.Alive(runtime.PIDFile)
		if observeErr != nil {
			return errors.Join(fallbackErr, observeErr)
		}
		if alive {
			return nil
		}
		return fallbackErr
	}
	startError := func(cause error) error {
		return &StartError{Executable: executable, LogPath: runtime.LogPath, Missing: errors.Is(cause, exec.ErrNotFound) || errors.Is(cause, os.ErrNotExist), Cause: cause}
	}
	if !request.WaitForCloudInit || runtime.SerialPath == "" {
		if err := runWithFallback(); err != nil {
			return Runtime{}, startError(err)
		}
		if err := c.configureOneShotNetworkBoot(ctx, request, runtime, hostArchitecture); err != nil {
			return Runtime{}, startError(err)
		}
		if err := c.captureProcessIdentity(ctx, &runtime); err != nil {
			return runtime, startError(err)
		}
		return runtime, nil
	}
	runErr := make(chan error, 1)
	go func() {
		runErr <- runWithFallback()
	}()
	var runResult <-chan error = runErr
	serialReady, runnerDone := false, false
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if !serialReady {
			stat := c.Stat
			if stat == nil {
				stat = os.Stat
			}
			if _, err := stat(runtime.SerialPath); err == nil {
				serialReady = true
			} else if !errors.Is(err, os.ErrNotExist) {
				return Runtime{}, startError(fmt.Errorf("inspect serial console log: %w", err))
			}
		}
		if serialReady && runnerDone {
			if err := c.captureProcessIdentity(ctx, &runtime); err != nil {
				return runtime, startError(err)
			}
			return runtime, nil
		}
		select {
		case err := <-runResult:
			runResult = nil
			if err != nil {
				return Runtime{}, startError(err)
			}
			if err := c.configureOneShotNetworkBoot(ctx, request, runtime, hostArchitecture); err != nil {
				return Runtime{}, startError(err)
			}
			runnerDone = true
		case <-ctx.Done():
			return Runtime{}, startError(ctx.Err())
		case <-ticker.C:
		}
	}
}

func (c *Live) configureOneShotNetworkBoot(ctx context.Context, request StartRequest, runtime Runtime, hostArchitecture string) error {
	if !needsOneShotNetworkBootDisarm(request, hostArchitecture) {
		return nil
	}
	monitor := c.monitor()
	bootIndexMonitor, ok := monitor.(BootIndexMonitor)
	if !ok {
		return &ControlError{
			Operation: "configure one-shot network boot", Socket: runtime.QMPPath,
			Cause: errors.New("QMP monitor does not support boot-index changes"),
		}
	}
	if err := action.Do(ctx, "configure QEMU one-shot network boot", func() error {
		deviceID, _ := oneShotNetworkBootDevice(request, hostArchitecture)
		return bootIndexMonitor.SetBootIndex(ctx, runtime.QMPPath, deviceID, -1)
	}); err != nil {
		return &ControlError{Operation: "configure one-shot network boot", Socket: runtime.QMPPath, Cause: err}
	}
	if err := action.Do(ctx, DescribeOperation(OperationResume), func() error {
		return monitor.Execute(ctx, runtime.QMPPath, "cont")
	}); err != nil {
		return &ControlError{Operation: "resume after configuring one-shot network boot", Socket: runtime.QMPPath, Cause: err}
	}
	return nil
}

func (c *Live) captureProcessIdentity(ctx context.Context, runtime *Runtime) error {
	if c.InspectProcess == nil {
		return nil
	}
	identity, alive, err := c.InspectProcess(runtime.PIDFile)
	if err != nil {
		return fmt.Errorf("inspect started QEMU process identity: %w", err)
	}
	if !alive || !identity.Complete() {
		arguments := []any{"pid_file", runtime.PIDFile, "alive", alive, "complete", identity.Complete()}
		arguments = append(arguments, logging.ProcessIdentity("observed", identity.PID, identity.StartTime, identity.HostBootID)...)
		logging.Debug(ctx, "started QEMU process identity is unavailable", arguments...)
		return errors.New("started QEMU process identity is unavailable")
	}
	runtime.PID = identity.PID
	runtime.ProcessStartTime = identity.StartTime
	runtime.HostBootID = identity.HostBootID
	arguments := []any{"pid_file", runtime.PIDFile}
	arguments = append(arguments, logging.ProcessIdentity("observed", identity.PID, identity.StartTime, identity.HostBootID)...)
	logging.Debug(ctx, "started QEMU process identity captured", arguments...)
	return nil
}

func removeStartArtifacts(ctx context.Context, directory *os.File, directoryPath string, guestAgent bool) error {
	artifacts := []struct {
		artifact string
		name     string
	}{{"PID file", "qemu.pid"}, {"QMP socket", "qmp.sock"}, {"QEMU log", "qemu.log"}, {"serial console log", "serial.log"}, {"serial console socket", serialSocketName}}
	if guestAgent {
		artifacts = append(artifacts, struct {
			artifact string
			name     string
		}{"guest agent socket", "guest-agent.sock"})
	}
	for _, stale := range artifacts {
		if err := action.Do(ctx, "remove stale QEMU "+stale.artifact, func() error {
			return removeRuntimeArtifact(directory, directoryPath, stale.name, stale.artifact)
		}); err != nil {
			return err
		}
		if stale.name == "qemu.pid" {
			logging.Debug(ctx, "stale QEMU PID file removed before start", "pid_file", filepath.Join(directoryPath, stale.name))
		}
	}
	return nil
}

func shouldFallbackFromKVM(logPath string, readFile func(string) ([]byte, error)) (bool, error) {
	data, err := readFile(logPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		return false, fmt.Errorf("inspect QEMU log for KVM fallback: %w", err)
	}
	output := strings.ToLower(string(data))
	for _, marker := range []string{
		"failed to create scratch vcpu with sve enabled",
		"failed to retrieve host cpu features",
	} {
		if strings.Contains(output, marker) {
			return true, nil
		}
	}
	return false, nil
}

func probeKVM() (returnErr error) {
	device, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err != nil {
		return fmt.Errorf("open /dev/kvm: %w", err)
	}
	defer func() {
		if closeErr := device.Close(); closeErr != nil {
			returnErr = errors.Join(returnErr, fmt.Errorf("close /dev/kvm: %w", closeErr))
		}
	}()
	return nil
}

func warnKVMFallback(err error) {
	log.Printf("vm: warning: KVM is unavailable; using QEMU software emulation: %v", err)
}

func (c *Live) Stop(ctx context.Context, target Target) error {
	arguments := []any{"machine", target.Name, "machine_id", target.ID, "pid_file", target.Runtime.PIDFile}
	arguments = append(arguments, logging.ProcessIdentity("saved", target.Runtime.PID, target.Runtime.ProcessStartTime, target.Runtime.HostBootID)...)
	logging.Debug(ctx, "graceful QEMU stop requested", arguments...)
	if err := c.control(ctx, target, "request shutdown", "system_powerdown"); err != nil {
		return err
	}
	if err := c.waitForExit(ctx, target.Runtime); err != nil {
		return &WaitError{Mode: "graceful", PIDFile: target.Runtime.PIDFile, Cause: err}
	}
	logging.Debug(ctx, "graceful QEMU stop completed", "machine", target.Name, "machine_id", target.ID, "pid_file", target.Runtime.PIDFile)
	return nil
}

func (c *Live) Kill(ctx context.Context, target Target) error {
	arguments := []any{"machine", target.Name, "machine_id", target.ID, "pid_file", target.Runtime.PIDFile}
	arguments = append(arguments, logging.ProcessIdentity("saved", target.Runtime.PID, target.Runtime.ProcessStartTime, target.Runtime.HostBootID)...)
	logging.Debug(ctx, "forced QEMU stop requested", arguments...)
	if err := c.control(ctx, target, "force stop", "quit"); err != nil {
		return err
	}
	if err := c.waitForExit(ctx, target.Runtime); err != nil {
		return &WaitError{Mode: "forced", PIDFile: target.Runtime.PIDFile, Cause: err}
	}
	logging.Debug(ctx, "forced QEMU stop completed", "machine", target.Name, "machine_id", target.ID, "pid_file", target.Runtime.PIDFile)
	return nil
}

func (c *Live) Pause(ctx context.Context, target Target) error {
	return c.control(ctx, target, "freeze", "stop")
}

func (c *Live) Resume(ctx context.Context, target Target) error {
	return c.control(ctx, target, "resume", "cont")
}

func (c *Live) AttachNIC(ctx context.Context, target Target, nic NIC) error {
	if err := c.validateSavedProcessIdentity(ctx, target.Runtime); err != nil {
		return err
	}
	monitor, ok := c.monitor().(NICMonitor)
	if !ok {
		return &ControlError{Operation: "attach network interface", Socket: target.Runtime.QMPPath, Cause: errors.New("QMP monitor does not support network attachment")}
	}
	if err := action.Do(ctx, DescribeOperation(OperationAttachNIC), func() error {
		return monitor.AttachNIC(ctx, target.Runtime.QMPPath, nic)
	}); err != nil {
		return &ControlError{Operation: "attach network interface", Socket: target.Runtime.QMPPath, Cause: err}
	}
	return nil
}

func (c *Live) ObserveNIC(ctx context.Context, target Target, nic NIC) (NICObservation, error) {
	if err := c.validateSavedProcessIdentity(ctx, target.Runtime); err != nil {
		return NICObservation{}, err
	}
	monitor, ok := c.monitor().(NICObservationMonitor)
	if !ok {
		return NICObservation{}, &ControlError{Operation: "inspect network interface", Socket: target.Runtime.QMPPath, Cause: errors.New("QMP monitor does not support network observation")}
	}
	observation, err := action.DoValue(ctx, DescribeOperation(OperationObserveNIC), func() (NICObservation, error) {
		return monitor.ObserveNIC(ctx, target.Runtime.QMPPath, nic)
	})
	if err != nil {
		return NICObservation{}, &ControlError{Operation: "inspect network interface", Socket: target.Runtime.QMPPath, Cause: err}
	}
	return observation, nil
}

func (c *Live) RemoveNICBackend(ctx context.Context, target Target, nic NIC) error {
	if err := c.validateSavedProcessIdentity(ctx, target.Runtime); err != nil {
		return err
	}
	monitor, ok := c.monitor().(NICBackendMonitor)
	if !ok {
		return &ControlError{Operation: "remove network backend", Socket: target.Runtime.QMPPath, Cause: errors.New("QMP monitor does not support network backend cleanup")}
	}
	if err := action.Do(ctx, DescribeOperation(OperationRemoveNICBackend), func() error {
		return monitor.RemoveNICBackend(ctx, target.Runtime.QMPPath, nic)
	}); err != nil {
		return &ControlError{Operation: "remove network backend", Socket: target.Runtime.QMPPath, Cause: err}
	}
	return nil
}

func (c *Live) control(ctx context.Context, target Target, operation, command string) error {
	if err := c.validateSavedProcessIdentity(ctx, target.Runtime); err != nil {
		return err
	}
	description := "send QEMU control command"
	switch command {
	case "system_powerdown":
		description = DescribeOperation(OperationStop)
	case "quit":
		description = DescribeOperation(OperationKill)
	case "stop":
		description = DescribeOperation(OperationPause)
	case "cont":
		description = DescribeOperation(OperationResume)
	}
	if err := action.Do(ctx, description, func() error {
		return c.monitor().Execute(ctx, target.Runtime.QMPPath, command)
	}); err != nil {
		return &ControlError{Operation: operation, Socket: target.Runtime.QMPPath, Cause: err}
	}
	return nil
}

func (c *Live) PublishPort(ctx context.Context, target Target, forward PortForward) error {
	if err := c.validateSavedProcessIdentity(ctx, target.Runtime); err != nil {
		return err
	}
	command := fmt.Sprintf("hostfwd_add egress %s:%s:%d-:%d", forward.Protocol, forward.ListenAddress, forward.HostPort, forward.GuestPort)
	output, err := action.DoValue(ctx, DescribeOperation(OperationPublishPort), func() (string, error) {
		return c.monitor().HumanMonitorCommand(ctx, target.Runtime.QMPPath, command)
	})
	if err != nil {
		return &ControlError{Operation: "publish port", Socket: target.Runtime.QMPPath, Cause: err}
	}
	if strings.TrimSpace(output) != "" {
		return &ForwardError{Operation: "publish", Forward: forward, Output: strings.TrimSpace(output), Cause: errors.New("QEMU rejected port publication")}
	}
	return nil
}

func (c *Live) UnpublishPort(ctx context.Context, target Target, forward PortForward) error {
	if err := c.validateSavedProcessIdentity(ctx, target.Runtime); err != nil {
		return err
	}
	command := fmt.Sprintf("hostfwd_remove egress %s:%s:%d", forward.Protocol, forward.ListenAddress, forward.HostPort)
	output, err := action.DoValue(ctx, DescribeOperation(OperationUnpublishPort), func() (string, error) {
		return c.monitor().HumanMonitorCommand(ctx, target.Runtime.QMPPath, command)
	})
	if err != nil {
		return &ControlError{Operation: "remove port publication", Socket: target.Runtime.QMPPath, Cause: err}
	}
	normalized := strings.ToLower(strings.TrimSpace(output))
	if normalized != "" && !strings.Contains(normalized, "removed") {
		return &ForwardError{Operation: "unpublish", Forward: forward, Output: strings.TrimSpace(output), Cause: errors.New("QEMU rejected port publication removal")}
	}
	return nil
}

func (c *Live) Observe(ctx context.Context, target Target) (Observation, error) {
	_, alive, err := c.observeRuntimeProcess(target.Runtime)
	if err != nil {
		return Observation{}, err
	}
	logging.Debug(ctx, "QEMU PID liveness observed", "machine", target.Name, "machine_id", target.ID, "pid_file", target.Runtime.PIDFile, "alive", alive)
	if alive {
		if err := c.validateSavedProcessIdentity(ctx, target.Runtime); err != nil {
			return Observation{}, err
		}
		return Observation{State: RuntimeRunning}, nil
	}
	return Observation{State: RuntimeStopped}, nil
}

func (c *Live) ObserveProcess(ctx context.Context, target Target) (ProcessObservation, error) {
	if err := ctx.Err(); err != nil {
		return ProcessObservation{}, err
	}
	identity, alive, err := c.observeRuntimeProcess(target.Runtime)
	if err != nil {
		return ProcessObservation{}, err
	}
	arguments := []any{"machine", target.Name, "machine_id", target.ID, "pid_file", target.Runtime.PIDFile, "alive", alive}
	arguments = append(arguments, logging.ProcessIdentity("observed", identity.PID, identity.StartTime, identity.HostBootID)...)
	logging.Debug(ctx, "QEMU process identity observed", arguments...)
	return ProcessObservation{Alive: alive, PID: identity.PID, StartTime: identity.StartTime, HostBootID: identity.HostBootID}, nil
}

func (c *Live) waitForExit(ctx context.Context, runtime Runtime) error {
	if !runtimeProcessIdentityComplete(runtime) || c.InspectIdentity == nil {
		return c.process().Wait(ctx, runtime.PIDFile)
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		_, alive, err := c.observeRuntimeProcess(runtime)
		if err != nil {
			return err
		}
		if !alive {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for QEMU process %d: %w", runtime.PID, ctx.Err())
		case <-ticker.C:
		}
	}
}

func (c *Live) observeRuntimeProcess(runtime Runtime) (runtimeprocess.Identity, bool, error) {
	inspectPIDFile := c.InspectProcess
	if inspectPIDFile == nil {
		inspectPIDFile = InspectProcess
	}
	if !runtimeProcessIdentityComplete(runtime) || c.InspectIdentity == nil {
		return inspectPIDFile(runtime.PIDFile)
	}

	observedSaved, savedAlive, err := c.observeSavedProcessIdentity(runtime)
	if err != nil {
		return runtimeprocess.Identity{}, false, err
	}
	observedPIDFile, pidFileAlive, err := inspectPIDFile(runtime.PIDFile)
	if err != nil {
		return runtimeprocess.Identity{}, false, err
	}
	if pidFileAlive && !runtimeProcessIdentityMatches(runtime, observedPIDFile) {
		return runtimeprocess.Identity{}, false, processIdentityError(runtime, observedPIDFile)
	}
	if savedAlive {
		return observedSaved, true, nil
	}
	if pidFileAlive {
		return observedPIDFile, true, nil
	}
	return runtimeprocess.Identity{}, false, nil
}

func (c *Live) observeSavedProcessIdentity(runtime Runtime) (runtimeprocess.Identity, bool, error) {
	observed, err := c.InspectIdentity(runtime.PID)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return runtimeprocess.Identity{}, false, nil
		}
		return runtimeprocess.Identity{}, false, fmt.Errorf("inspect saved QEMU process identity: %w", err)
	}
	if !runtimeProcessIdentityMatches(runtime, observed) || processIdentityExited(observed) {
		return observed, false, nil
	}
	return observed, true, nil
}

func runtimeProcessIdentityComplete(runtime Runtime) bool {
	return runtime.PID > 0 && runtime.ProcessStartTime > 0 && strings.TrimSpace(runtime.HostBootID) != ""
}

func runtimeProcessIdentityMatches(runtime Runtime, observed runtimeprocess.Identity) bool {
	return runtime.PID == observed.PID && runtime.ProcessStartTime == observed.StartTime && runtime.HostBootID == observed.HostBootID
}

func processIdentityExited(identity runtimeprocess.Identity) bool {
	return identity.State == 'Z' || identity.State == 'X' || identity.State == 'x'
}

func processIdentityError(runtime Runtime, observed runtimeprocess.Identity) error {
	return &ProcessIdentityError{
		SavedPID: runtime.PID, SavedStartTime: runtime.ProcessStartTime, SavedHostBootID: runtime.HostBootID,
		ObservedPID: observed.PID, ObservedStartTime: observed.StartTime, ObservedHostBootID: observed.HostBootID,
	}
}

func (c *Live) ObserveLaunch(ctx context.Context, target Target) (LaunchObservation, error) {
	present, err := FindLaunchProcess(ctx, target)
	return LaunchObservation{Present: present}, err
}

func (c *Live) validateSavedProcessIdentity(ctx context.Context, runtime Runtime) error {
	if c.InspectProcess == nil || runtime.PID < 1 || runtime.ProcessStartTime == 0 || runtime.HostBootID == "" {
		arguments := []any{"pid_file", runtime.PIDFile, "complete", false}
		arguments = append(arguments, logging.ProcessIdentity("saved", runtime.PID, runtime.ProcessStartTime, runtime.HostBootID)...)
		logging.Debug(ctx, "saved QEMU process identity validation skipped", arguments...)
		return nil
	}
	observed, alive, err := c.InspectProcess(runtime.PIDFile)
	if err != nil {
		return fmt.Errorf("inspect QEMU process identity: %w", err)
	}
	arguments := []any{"pid_file", runtime.PIDFile, "alive", alive}
	arguments = append(arguments, logging.ProcessIdentity("saved", runtime.PID, runtime.ProcessStartTime, runtime.HostBootID)...)
	arguments = append(arguments, logging.ProcessIdentity("observed", observed.PID, observed.StartTime, observed.HostBootID)...)
	if !alive {
		logging.Debug(ctx, "saved QEMU process identity validation observed stopped runtime", arguments...)
		return nil
	}
	if observed.PID == runtime.PID && observed.StartTime == runtime.ProcessStartTime && observed.HostBootID == runtime.HostBootID {
		logging.Debug(ctx, "saved QEMU process identity matched", arguments...)
		return nil
	}
	logging.Debug(ctx, "saved QEMU process identity mismatched", arguments...)
	return &ProcessIdentityError{
		SavedPID: runtime.PID, SavedStartTime: runtime.ProcessStartTime, SavedHostBootID: runtime.HostBootID,
		ObservedPID: observed.PID, ObservedStartTime: observed.StartTime, ObservedHostBootID: observed.HostBootID,
	}
}

func (c *Live) RuntimeState(ctx context.Context, target Target) (RuntimeState, error) {
	observation, err := c.Observe(ctx, target)
	if err != nil || observation.State == RuntimeStopped {
		return observation.State, err
	}
	monitor, ok := c.monitor().(StatusMonitor)
	if !ok {
		return observation.State, nil
	}
	return monitor.Status(ctx, target.Runtime.QMPPath)
}

func (c *Live) PortForwardPresent(ctx context.Context, target Target, forward PortForward) (bool, error) {
	if err := c.validateSavedProcessIdentity(ctx, target.Runtime); err != nil {
		return false, err
	}
	output, err := c.monitor().HumanMonitorCommand(ctx, target.Runtime.QMPPath, "info usernet")
	if err != nil {
		return false, &ControlError{Operation: "inspect port publications", Socket: target.Runtime.QMPPath, Cause: err}
	}
	return usernetHasForward(output, forward), nil
}

func usernetHasForward(output string, forward PortForward) bool {
	wantProtocol := strings.ToUpper(forward.Protocol) + "[HOST_FORWARD]"
	for _, line := range strings.Split(output, "\n") {
		fields := strings.Fields(strings.TrimSpace(line))
		if len(fields) < 6 || strings.ToUpper(fields[0]) != wantProtocol {
			continue
		}
		hostPort, hostErr := strconv.Atoi(fields[3])
		guestPort, guestErr := strconv.Atoi(fields[5])
		if hostErr != nil || guestErr != nil || hostPort != forward.HostPort || guestPort != forward.GuestPort {
			continue
		}
		if fields[2] == forward.ListenAddress || fields[2] == "*" && (forward.ListenAddress == "" || forward.ListenAddress == "0.0.0.0") {
			return true
		}
	}
	return false
}

func (c *Live) monitor() Monitor {
	if c.Monitor != nil {
		return c.Monitor
	}
	return newMonitor()
}

func (c *Live) process() Process {
	if c.Process != nil {
		return c.Process
	}
	return osProcess{}
}
