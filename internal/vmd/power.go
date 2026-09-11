// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"os"
	"path/filepath"
	"sync"
	"time"

	clientvsock "github.com/nvidia-dev/vmctl/internal/clients/vsock"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/internal/lifecycle"
	"github.com/nvidia-dev/vmctl/internal/logging"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

const (
	BMCPowerPort      uint32 = 4051
	maximumBMCRequest        = 4 << 10
)

type PowerServer interface {
	Serve(context.Context) error
}

type PowerListener interface {
	Accept() (clientvsock.Conn, error)
	Close() error
}

type PowerListenerFactory func(uint32) (PowerListener, error)

type PowerRequestBroker interface {
	State(context.Context, uint32) (string, error)
	Apply(context.Context, uint32, string) (string, error)
	BootDevice(context.Context, uint32) (string, error)
	SetBootDevice(context.Context, uint32, string) (string, error)
}

type powerRequest struct {
	Version    int    `json:"version,omitempty"`
	MediaID    string `json:"media_id,omitempty"`
	Operation  string `json:"operation"`
	Action     string `json:"action,omitempty"`
	BootDevice string `json:"boot_device,omitempty"`
}

type powerResponse struct {
	Version    int                    `json:"version,omitempty"`
	Selection  *bootSelectionResponse `json:"selection,omitempty"`
	PowerState string                 `json:"power_state,omitempty"`
	BootDevice string                 `json:"boot_device,omitempty"`
	Error      string                 `json:"error,omitempty"`
}

type PowerService struct {
	Port     uint32
	Listen   PowerListenerFactory
	Broker   PowerRequestBroker
	Deadline time.Duration
	stateMu  *stateAccess
}

func NewPowerService(registry StateRegistry, runner CommandRunner, configs ...vmdconfig.VMDConfig) *PowerService {
	config := vmdconfig.Default()
	if len(configs) > 0 && configs[0] != (vmdconfig.VMDConfig{}) {
		config = configs[0]
	}
	return &PowerService{
		Port: BMCPowerPort,
		Listen: func(port uint32) (PowerListener, error) {
			return clientvsock.Listen(port)
		},
		Broker:   &PowerBroker{Registry: registry, Executor: &PowerCommandExecutor{RunCommand: runner}, targetLocks: make(map[string]chan struct{})},
		Deadline: config.RequestTimeout,
	}
}

func (s *PowerService) Serve(ctx context.Context) (returnErr error) {
	if s.Listen == nil || s.Broker == nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power service is not configured"}
	}
	port := s.Port
	if port == 0 {
		port = BMCPowerPort
	}
	listener, err := s.Listen(port)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := listener.Close(); closeErr != nil && !errors.Is(closeErr, io.ErrClosedPipe) {
			returnErr = retainCleanup(returnErr, closeErr)
		}
	}()
	stopAccept := context.AfterFunc(ctx, func() {
		if closeErr := listener.Close(); closeErr != nil && !errors.Is(closeErr, io.ErrClosedPipe) {
			log.Printf("vm daemon: close BMC power listener after cancellation: %v", closeErr)
		}
	})
	defer stopAccept()
	var handlers sync.WaitGroup
	defer handlers.Wait()
	for {
		connection, err := listener.Accept()
		if err != nil {
			if context.Cause(ctx) != nil || errors.Is(err, io.ErrClosedPipe) {
				return nil
			}
			return err
		}
		handlers.Add(1)
		go func() {
			defer handlers.Done()
			if err := s.handle(ctx, connection); err != nil {
				log.Printf("vm daemon: BMC power request failed: %v", err)
			}
		}()
	}
}

func (s *PowerService) handle(ctx context.Context, connection clientvsock.Conn) (returnErr error) {
	defer func() {
		if closeErr := connection.Close(); closeErr != nil {
			returnErr = retainCleanup(returnErr, closeErr)
		}
	}()
	stopCancellation := context.AfterFunc(ctx, func() {
		if closeErr := connection.Close(); closeErr != nil {
			log.Printf("vm daemon: close BMC power connection after cancellation: %v", closeErr)
		}
	})
	defer stopCancellation()
	deadline := s.Deadline
	if deadline <= 0 {
		deadline = vmdconfig.Default().RequestTimeout
	}
	if err := connection.SetDeadline(time.Now().Add(deadline)); err != nil {
		return err
	}
	decoder := json.NewDecoder(io.LimitReader(connection, maximumBMCRequest+1))
	decoder.DisallowUnknownFields()
	var request powerRequest
	if err := decoder.Decode(&request); err != nil {
		return s.respond(connection, powerResponse{Error: "invalid BMC power request"}, err)
	}
	if decoder.InputOffset() > maximumBMCRequest {
		return s.respond(connection, powerResponse{Error: "BMC power request is too large"}, nil)
	}
	requestCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	if s.stateMu != nil {
		if err := s.stateMu.RLock(requestCtx); err != nil {
			return err
		}
		defer s.stateMu.RUnlock()
	}
	var powerState, bootDevice string
	var err error
	if request.Operation == "set_boot_media" || request.Operation == "boot_selection" {
		if request.Version != bootSelectionProtocolVersion || request.Action != "" || request.BootDevice != "" ||
			(request.Operation == "boot_selection" && request.MediaID != "") {
			err = &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC boot selection request is invalid"}
			return s.respond(connection, powerResponse{Error: safePowerError(err)}, err)
		}
		broker, ok := s.Broker.(bootSelectionBroker)
		if !ok {
			err = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC media boot selection is not supported"}
			return s.respond(connection, powerResponse{Error: safePowerError(err)}, err)
		}
		var selection bootSelectionResponse
		if request.Operation == "set_boot_media" {
			selection, err = broker.SetBootMedia(requestCtx, connection.PeerCID(), request.MediaID)
		} else {
			selection, err = broker.BootSelection(requestCtx, connection.PeerCID())
		}
		if err != nil {
			return s.respond(connection, powerResponse{Error: safePowerError(err)}, err)
		}
		return s.respond(connection, powerResponse{Version: bootSelectionProtocolVersion, Selection: &selection}, nil)
	}
	if request.Version != 0 || request.MediaID != "" {
		err = &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC power request contains unsupported boot selection fields"}
		return s.respond(connection, powerResponse{Error: safePowerError(err)}, err)
	}
	switch request.Operation {
	case "state":
		if request.Action != "" || request.BootDevice != "" {
			err = &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "state request must not include a value"}
		} else {
			powerState, err = s.Broker.State(requestCtx, connection.PeerCID())
		}
	case "apply":
		if request.BootDevice != "" {
			err = &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "power request must not include a boot device"}
		} else {
			powerState, err = s.Broker.Apply(requestCtx, connection.PeerCID(), request.Action)
		}
	case "boot_device":
		if request.Action != "" || request.BootDevice != "" {
			err = &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "boot device request must not include a value"}
		} else {
			bootDevice, err = s.Broker.BootDevice(requestCtx, connection.PeerCID())
		}
	case "set_boot_device":
		if request.Action != "" {
			err = &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "set boot device request must not include a power action"}
		} else {
			bootDevice, err = s.Broker.SetBootDevice(requestCtx, connection.PeerCID(), request.BootDevice)
		}
	default:
		err = &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC power operation is not supported"}
	}
	if err != nil {
		return s.respond(connection, powerResponse{Error: safePowerError(err)}, err)
	}
	return s.respond(connection, powerResponse{PowerState: powerState, BootDevice: bootDevice}, nil)
}

func (s *PowerService) respond(connection clientvsock.Conn, response powerResponse, related error) error {
	if err := json.NewEncoder(connection).Encode(response); err != nil {
		writeErr := &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power response cannot be sent", Cause: err}
		if related != nil {
			return diagnostic.WithRelated(writeErr, related)
		}
		return writeErr
	}
	return related
}

func safePowerError(err error) string {
	if structured := diagnostic.Primary(err); structured != nil && structured.Summary != "" {
		return structured.Summary
	}
	return "BMC power request failed"
}

type PowerExecutor interface {
	Inspect(context.Context, string, string, vmdconfig.VMDConfig) (domain.Machine, error)
	Apply(context.Context, string, string, string, vmdconfig.VMDConfig) error
}

type PowerBroker struct {
	Registry         StateRegistry
	Executor         PowerExecutor
	OpenStore        state.StoreOpener
	RequestReconcile func(string, vmdconfig.VMDConfig, string)
	mu               sync.Mutex
	targetLocks      map[string]chan struct{}
}

type resolvedPowerBinding struct {
	Directory string
	Binding   domain.PowerBinding
	Config    vmdconfig.VMDConfig
}

func (b *PowerBroker) State(ctx context.Context, peerCID uint32) (powerState string, returnErr error) {
	resolved, _, err := b.resolve(ctx, peerCID)
	if err != nil {
		return "", err
	}
	operationCtx, cancel := context.WithTimeout(ctx, resolved.Config.PowerRequestTimeout)
	defer cancel()
	defer func() {
		returnErr = powerOperationTimeout(ctx, operationCtx, resolved.Config.PowerRequestTimeout, returnErr)
	}()
	release, err := b.acquireTarget(operationCtx, resolved.Binding.TargetMachineID)
	if err != nil {
		return "", err
	}
	defer release()
	target, err := b.Executor.Inspect(operationCtx, resolved.Directory, resolved.Binding.TargetMachineID, resolved.Config)
	if err != nil {
		return "", err
	}
	return machinePowerState(target)
}

func (b *PowerBroker) Apply(ctx context.Context, peerCID uint32, action string) (powerState string, returnErr error) {
	if !supportedPowerAction(action) {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC power action is not supported"}
	}
	resolved, _, err := b.resolve(ctx, peerCID)
	if err != nil {
		return "", err
	}
	operationCtx, cancel := context.WithTimeout(ctx, resolved.Config.PowerRequestTimeout)
	defer cancel()
	defer func() {
		returnErr = powerOperationTimeout(ctx, operationCtx, resolved.Config.PowerRequestTimeout, returnErr)
	}()
	release, err := b.acquireTarget(operationCtx, resolved.Binding.TargetMachineID)
	if err != nil {
		return "", err
	}
	defer release()
	if restartPowerAction(action) {
		if b.RequestReconcile == nil {
			return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power restart reconciliation is unavailable"}
		}
		if _, err := b.requestRestart(operationCtx, resolved, action != "GracefulRestart"); err != nil {
			return "", err
		}
		b.RequestReconcile(resolved.Directory, resolved.Config, resolved.Binding.TargetMachineID)
		return "on", nil
	}
	current, err := b.Executor.Inspect(operationCtx, resolved.Directory, resolved.Binding.TargetMachineID, resolved.Config)
	if err != nil {
		return "", err
	}
	if action == "ForceOff" && current.State == domain.MachineStopped && current.Runtime != nil {
		if err := b.Executor.Apply(operationCtx, resolved.Directory, resolved.Binding.TargetMachineID, action, resolved.Config); err != nil {
			return "", err
		}
		return "off", nil
	}
	state, err := machinePowerState(current)
	if err != nil {
		return "", err
	}
	if action == "On" || action == "ForceOn" {
		if state == "on" {
			return state, nil
		}
	} else if action == "ForceOff" || action == "GracefulShutdown" {
		if state == "off" {
			return state, nil
		}
	} else if current.State == domain.MachineStopped {
		return "", &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "BMC power restart requires a running target"}
	}
	if err := b.Executor.Apply(operationCtx, resolved.Directory, resolved.Binding.TargetMachineID, action, resolved.Config); err != nil {
		return "", err
	}
	if action == "ForceOff" || action == "GracefulShutdown" {
		return "off", nil
	}
	return "on", nil
}

func (b *PowerBroker) requestRestart(ctx context.Context, resolved resolvedPowerBinding, force bool) (_ domain.Machine, returnErr error) {
	store, releaseStore, err := openPowerStore(b.OpenStore, resolved.Directory, resolved.Config)
	if err != nil {
		return domain.Machine{}, err
	}
	defer func() {
		if releaseErr := releaseStore(); releaseErr != nil {
			returnErr = retainCleanup(returnErr, releaseErr)
		}
	}()
	return lifecycle.NewMachineService(store, nil, nil, nil, resolved.Config).RequestRestart(
		ctx, resolved.Binding.TargetMachineID, force,
	)
}

func (b *PowerBroker) BootDevice(ctx context.Context, peerCID uint32) (bootDevice string, returnErr error) {
	resolved, _, err := b.resolve(ctx, peerCID)
	if err != nil {
		return "", err
	}
	operationCtx, cancel := context.WithTimeout(ctx, resolved.Config.PowerRequestTimeout)
	defer cancel()
	defer func() {
		returnErr = powerOperationTimeout(ctx, operationCtx, resolved.Config.PowerRequestTimeout, returnErr)
	}()
	release, err := b.acquireTarget(operationCtx, resolved.Binding.TargetMachineID)
	if err != nil {
		return "", err
	}
	defer release()
	return withBoundTarget(operationCtx, b.OpenStore, resolved, func(_ *state.Store, target domain.Machine) (string, error) {
		return machineBootDevice(target), nil
	})
}

func (b *PowerBroker) SetBootDevice(ctx context.Context, peerCID uint32, bootDevice string) (result string, returnErr error) {
	if bootDevice != "disk" && bootDevice != "network" {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC boot device is not supported"}
	}
	resolved, _, err := b.resolve(ctx, peerCID)
	if err != nil {
		return "", err
	}
	operationCtx, cancel := context.WithTimeout(ctx, resolved.Config.PowerRequestTimeout)
	defer cancel()
	defer func() {
		returnErr = powerOperationTimeout(ctx, operationCtx, resolved.Config.PowerRequestTimeout, returnErr)
	}()
	release, err := b.acquireTarget(operationCtx, resolved.Binding.TargetMachineID)
	if err != nil {
		return "", err
	}
	defer release()
	return withBoundTarget(operationCtx, b.OpenStore, resolved, func(store *state.Store, target domain.Machine) (string, error) {
		_, err := store.Update(operationCtx, target.ID, func(current *domain.Machine) error {
			if bootDevice == "network" && current.PendingMediaBoot != nil {
				return conflictingBootSelection()
			}
			current.PendingBootOnceNetwork = bootDevice == "network"
			if bootDevice == "disk" {
				current.PendingMediaBoot = nil
			}
			return nil
		})
		if err != nil {
			return "", err
		}
		return bootDevice, nil
	})
}

func withBoundTarget[T any](ctx context.Context, open state.StoreOpener, resolved resolvedPowerBinding, operation func(*state.Store, domain.Machine) (T, error)) (_ T, returnErr error) {
	var zero T
	store, releaseStore, err := openPowerStore(open, resolved.Directory, resolved.Config)
	if err != nil {
		return zero, err
	}
	defer func() {
		if closeErr := releaseStore(); closeErr != nil {
			returnErr = retainCleanup(returnErr, closeErr)
		}
	}()
	release, err := store.ClaimMachineOperation(ctx, resolved.Binding.TargetMachineID)
	if err != nil {
		return zero, err
	}
	defer func() {
		if releaseErr := release(); releaseErr != nil {
			returnErr = retainCleanup(returnErr, releaseErr)
		}
	}()
	target, err := store.Resolve(ctx, resolved.Binding.TargetMachineID)
	if err != nil {
		return zero, err
	}
	return operation(store, target)
}

func machineBootDevice(machine domain.Machine) string {
	if machine.PendingMediaBoot != nil {
		return "media"
	}
	if machine.PendingBootOnceNetwork {
		return "network"
	}
	return "disk"
}

func (b *PowerBroker) resolve(ctx context.Context, peerCID uint32) (resolvedPowerBinding, domain.Machine, error) {
	if b.Registry == nil || b.Executor == nil {
		return resolvedPowerBinding{}, domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power broker is unavailable"}
	}
	directories, err := b.Registry.Directories()
	if err != nil {
		return resolvedPowerBinding{}, domain.Machine{}, err
	}
	var candidates []resolvedPowerBinding
	var related []error
	for _, directory := range directories {
		config := vmdconfig.Default()
		if registry, ok := b.Registry.(StateConfigurationRegistry); ok {
			config, err = registry.Configuration(directory)
			if err != nil {
				related = append(related, err)
				continue
			}
		}
		if _, err := os.Stat(filepath.Join(directory, "state.db")); err != nil {
			related = append(related, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "registered state database cannot be inspected", Fields: []diagnostic.Field{{Label: "expected path", Value: filepath.Join(directory, "state.db")}}, Cause: err})
			continue
		}
		store, releaseStore, err := openPowerStore(b.OpenStore, directory, config)
		if err != nil {
			related = append(related, err)
			continue
		}
		binding, bindingErr := store.PowerBindingForCID(ctx, peerCID)
		closeErr := releaseStore()
		if bindingErr == nil {
			bmc, inspectErr := b.Executor.Inspect(ctx, directory, binding.BMCMachineID, config)
			if inspectErr != nil {
				related = append(related, inspectErr)
			} else if bmc.VsockCID == peerCID && (bmc.State == domain.MachineRunning || bmc.State == domain.MachineFrozen) {
				candidates = append(candidates, resolvedPowerBinding{Directory: directory, Binding: binding, Config: config})
			}
		} else if !errors.Is(bindingErr, identifier.ErrNotFound) {
			related = append(related, bindingErr)
		}
		if closeErr != nil {
			related = append(related, closeErr)
		}
	}
	if len(candidates) == 0 {
		failure := &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "BMC peer is not authorized to control a machine", Fields: []diagnostic.Field{{Label: "peer CID", Value: fmt.Sprint(peerCID)}}, Hint: "declare power_target for this BMC in the stack and run 'vm stack up'"}
		if len(related) != 0 {
			failure.Related = related
		}
		return resolvedPowerBinding{}, domain.Machine{}, failure
	}
	if len(candidates) != 1 {
		return resolvedPowerBinding{}, domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "BMC peer identity is ambiguous across registered state directories", Fields: []diagnostic.Field{{Label: "peer CID", Value: fmt.Sprint(peerCID)}}, Hint: "use unique BMC vsock CIDs or remove stale daemon state-directory registrations"}
	}
	resolved := candidates[0]
	target, err := b.Executor.Inspect(ctx, resolved.Directory, resolved.Binding.TargetMachineID, resolved.Config)
	if err != nil {
		return resolvedPowerBinding{}, domain.Machine{}, err
	}
	return resolved, target, nil
}

func openPowerStore(open state.StoreOpener, directory string, config vmdconfig.VMDConfig) (*state.Store, func() error, error) {
	if open != nil {
		return open(directory, config)
	}
	store, err := state.New(directory, config)
	if err != nil {
		return nil, nil, err
	}
	return store, store.Close, nil
}

func (b *PowerBroker) targetLock(target string) chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.targetLocks == nil {
		b.targetLocks = make(map[string]chan struct{})
	}
	lock := b.targetLocks[target]
	if lock == nil {
		lock = make(chan struct{}, 1)
		lock <- struct{}{}
		b.targetLocks[target] = lock
	}
	return lock
}

func (b *PowerBroker) acquireTarget(ctx context.Context, target string) (func(), error) {
	lock := b.targetLock(target)
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-lock:
		return func() { lock <- struct{}{} }, nil
	}
}

func powerOperationTimeout(parent, operation context.Context, timeout time.Duration, err error) error {
	if err == nil || parent.Err() != nil || !errors.Is(context.Cause(operation), context.DeadlineExceeded) {
		return err
	}
	return &diagnostic.Error{
		Code: diagnostic.CodeTimeout, Summary: "BMC power operation timed out",
		Fields: []diagnostic.Field{{Label: "configured timeout", Value: timeout.String()}},
		Cause:  err,
	}
}

func machinePowerState(machine domain.Machine) (string, error) {
	switch machine.State {
	case domain.MachineRunning, domain.MachineFrozen:
		return "on", nil
	case domain.MachineStopped:
		if machine.Runtime != nil {
			return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "target machine runtime is being recovered", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "runtime generation", Value: machine.Runtime.Generation}, {Label: "runtime phase", Value: string(machine.Runtime.Phase)}}}
		}
		return "off", nil
	default:
		return "", &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "target machine has an unsupported power state"}
	}
}

func supportedPowerAction(action string) bool {
	switch action {
	case "On", "ForceOn", "ForceOff", "PowerCycle", "ACPowerCycle", "ForceRestart", "GracefulRestart", "GracefulShutdown":
		return true
	default:
		return false
	}
}

func restartPowerAction(action string) bool {
	switch action {
	case "PowerCycle", "ACPowerCycle", "ForceRestart", "GracefulRestart":
		return true
	default:
		return false
	}
}

type PowerCommandExecutor struct {
	RunCommand CommandRunner
	LogFile    *os.File
}

func (e *PowerCommandExecutor) Inspect(ctx context.Context, directory, target string, config vmdconfig.VMDConfig) (domain.Machine, error) {
	stdout, err := e.run(ctx, directory, config, "inspect", target)
	if err != nil {
		return domain.Machine{}, err
	}
	var machine domain.Machine
	if err := json.Unmarshal(stdout, &machine); err != nil {
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon command returned an invalid machine record", Cause: err, CauseSensitive: true}
	}
	return machine, nil
}

func (e *PowerCommandExecutor) Apply(ctx context.Context, directory, target, action string, config vmdconfig.VMDConfig) error {
	var arguments []string
	switch action {
	case "On", "ForceOn":
		arguments = []string{"start", target}
	case "GracefulShutdown":
		arguments = []string{"stop", target}
	case "ForceOff":
		arguments = []string{"kill", target}
	default:
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC power action is not supported"}
	}
	_, err := e.run(ctx, directory, config, arguments...)
	return err
}

func (e *PowerCommandExecutor) run(ctx context.Context, stateDirectory string, config vmdconfig.VMDConfig, arguments ...string) ([]byte, error) {
	if e.RunCommand == nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power command runner is unavailable"}
	}
	var stdout bytes.Buffer
	stderr := io.Writer(io.Discard)
	if e.LogFile != nil {
		stderr = e.LogFile
		logger, err := logging.New(e.LogFile, config.LogLevel)
		if err != nil {
			return nil, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC power request logging could not be configured", Cause: err}
		}
		ctx = logging.WithLogger(ctx, logger)
	}
	exitCode, err := e.RunCommand(ctx, CommandInvocation{
		Arguments: append([]string{"--state-dir", stateDirectory}, arguments...),
		Directory: stateDirectory, Environment: os.Environ(), StateDir: stateDirectory, Configuration: config,
		Stdin: bytes.NewReader(nil), Stdout: &stdout, Stderr: stderr,
	})
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power operation could not be completed", Cause: err, CauseSensitive: true}
	}
	if exitCode != 0 {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power operation could not be completed", Fields: []diagnostic.Field{{Label: "exit status", Value: fmt.Sprint(exitCode)}}, CauseSensitive: true}
	}
	return stdout.Bytes(), nil
}
