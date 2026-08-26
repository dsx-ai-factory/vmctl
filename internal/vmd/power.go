// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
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

	clientvmworker "github.com/nvidia-dev/vmctl/internal/clients/vmworker"
	clientvsock "github.com/nvidia-dev/vmctl/internal/clients/vsock"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/internal/state"
)

const (
	BMCPowerPort       uint32 = 4051
	bmcRequestDeadline        = 90 * time.Second
	maximumBMCRequest         = 4 << 10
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
}

type powerRequest struct {
	Operation string `json:"operation"`
	Action    string `json:"action,omitempty"`
}

type powerResponse struct {
	PowerState string `json:"power_state,omitempty"`
	Error      string `json:"error,omitempty"`
}

type PowerService struct {
	Port     uint32
	Listen   PowerListenerFactory
	Broker   PowerRequestBroker
	Deadline time.Duration
}

func NewPowerService(registry StateRegistry, executable func() (string, error)) *PowerService {
	return &PowerService{
		Port: BMCPowerPort,
		Listen: func(port uint32) (PowerListener, error) {
			return clientvsock.Listen(port)
		},
		Broker:   &PowerBroker{Registry: registry, Executor: &PowerCommandExecutor{Executable: executable}, targetLocks: make(map[string]*sync.Mutex)},
		Deadline: bmcRequestDeadline,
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
		deadline = bmcRequestDeadline
	}
	if err := connection.SetDeadline(time.Now().Add(deadline)); err != nil {
		return err
	}
	decoder := json.NewDecoder(io.LimitReader(connection, maximumBMCRequest+1))
	var request powerRequest
	if err := decoder.Decode(&request); err != nil {
		return s.respond(connection, powerResponse{Error: "invalid BMC power request"}, err)
	}
	if decoder.InputOffset() > maximumBMCRequest {
		return s.respond(connection, powerResponse{Error: "BMC power request is too large"}, nil)
	}
	requestCtx, cancel := context.WithTimeout(ctx, deadline)
	defer cancel()
	var powerState string
	var err error
	switch request.Operation {
	case "state":
		if request.Action != "" {
			err = &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "state request must not include a power action"}
		} else {
			powerState, err = s.Broker.State(requestCtx, connection.PeerCID())
		}
	case "apply":
		powerState, err = s.Broker.Apply(requestCtx, connection.PeerCID(), request.Action)
	default:
		err = &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC power operation is not supported"}
	}
	if err != nil {
		return s.respond(connection, powerResponse{Error: safePowerError(err)}, nil)
	}
	return s.respond(connection, powerResponse{PowerState: powerState}, nil)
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
	Inspect(context.Context, string, string) (domain.Machine, error)
	Apply(context.Context, string, string, string) error
}

type PowerBroker struct {
	Registry    StateRegistry
	Executor    PowerExecutor
	mu          sync.Mutex
	targetLocks map[string]*sync.Mutex
}

type resolvedPowerBinding struct {
	Directory string
	Binding   domain.PowerBinding
}

func (b *PowerBroker) State(ctx context.Context, peerCID uint32) (string, error) {
	resolved, _, err := b.resolve(ctx, peerCID)
	if err != nil {
		return "", err
	}
	lock := b.targetLock(resolved.Binding.TargetMachineID)
	lock.Lock()
	defer lock.Unlock()
	target, err := b.Executor.Inspect(ctx, resolved.Directory, resolved.Binding.TargetMachineID)
	if err != nil {
		return "", err
	}
	return machinePowerState(target)
}

func (b *PowerBroker) Apply(ctx context.Context, peerCID uint32, action string) (string, error) {
	if !supportedPowerAction(action) {
		return "", &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC power action is not supported"}
	}
	resolved, _, err := b.resolve(ctx, peerCID)
	if err != nil {
		return "", err
	}
	lock := b.targetLock(resolved.Binding.TargetMachineID)
	lock.Lock()
	defer lock.Unlock()
	current, err := b.Executor.Inspect(ctx, resolved.Directory, resolved.Binding.TargetMachineID)
	if err != nil {
		return "", err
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
	if err := b.Executor.Apply(ctx, resolved.Directory, resolved.Binding.TargetMachineID, action); err != nil {
		return "", err
	}
	if action == "ForceOff" || action == "GracefulShutdown" {
		return "off", nil
	}
	return "on", nil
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
		if _, err := os.Stat(filepath.Join(directory, "state.db")); err != nil {
			related = append(related, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "registered state database cannot be inspected", Fields: []diagnostic.Field{{Label: "expected path", Value: filepath.Join(directory, "state.db")}}, Cause: err})
			continue
		}
		store, err := state.New(directory)
		if err != nil {
			related = append(related, err)
			continue
		}
		binding, bindingErr := store.PowerBindingForCID(ctx, peerCID)
		closeErr := store.Close()
		if bindingErr == nil {
			bmc, inspectErr := b.Executor.Inspect(ctx, directory, binding.BMCMachineID)
			if inspectErr != nil {
				related = append(related, inspectErr)
			} else if bmc.VsockCID == peerCID && (bmc.State == domain.MachineRunning || bmc.State == domain.MachineFrozen) {
				candidates = append(candidates, resolvedPowerBinding{Directory: directory, Binding: binding})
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
	target, err := b.Executor.Inspect(ctx, resolved.Directory, resolved.Binding.TargetMachineID)
	if err != nil {
		return resolvedPowerBinding{}, domain.Machine{}, err
	}
	return resolved, target, nil
}

func (b *PowerBroker) targetLock(target string) *sync.Mutex {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.targetLocks == nil {
		b.targetLocks = make(map[string]*sync.Mutex)
	}
	lock := b.targetLocks[target]
	if lock == nil {
		lock = &sync.Mutex{}
		b.targetLocks[target] = lock
	}
	return lock
}

func machinePowerState(machine domain.Machine) (string, error) {
	switch machine.State {
	case domain.MachineRunning, domain.MachineFrozen:
		return "on", nil
	case domain.MachineStopped:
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

type PowerCommandExecutor struct {
	Executable func() (string, error)
	Worker     clientvmworker.Client
}

func (e *PowerCommandExecutor) Inspect(ctx context.Context, directory, target string) (domain.Machine, error) {
	stdout, err := e.run(ctx, directory, "inspect", target)
	if err != nil {
		return domain.Machine{}, err
	}
	var machine domain.Machine
	if err := json.Unmarshal(stdout, &machine); err != nil {
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon worker returned an invalid machine record", Cause: err, CauseSensitive: true}
	}
	return machine, nil
}

func (e *PowerCommandExecutor) Apply(ctx context.Context, directory, target, action string) error {
	var arguments []string
	switch action {
	case "On", "ForceOn":
		arguments = []string{"start", target}
	case "GracefulShutdown":
		arguments = []string{"stop", target}
	case "ForceOff":
		arguments = []string{"kill", target}
	case "GracefulRestart":
		arguments = []string{"restart", target}
	case "PowerCycle", "ACPowerCycle", "ForceRestart":
		arguments = []string{"restart", "--force", target}
	default:
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC power action is not supported"}
	}
	_, err := e.run(ctx, directory, arguments...)
	return err
}

func (e *PowerCommandExecutor) run(ctx context.Context, stateDirectory string, arguments ...string) ([]byte, error) {
	executable := e.Executable
	if executable == nil {
		executable = os.Executable
	}
	path, err := executable()
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon worker executable cannot be determined", Cause: err, CauseSensitive: true}
	}
	worker := e.Worker
	if worker == nil {
		worker = clientvmworker.NewLive()
	}
	stdout, err := worker.Output(ctx, path, stateDirectory, arguments)
	if err != nil {
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power operation could not be completed", Cause: err, CauseSensitive: true}
	}
	return stdout, nil
}
