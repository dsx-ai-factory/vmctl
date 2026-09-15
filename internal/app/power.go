// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/invocation"
	"github.com/nvidia-dev/vmctl/internal/logging"
	"github.com/nvidia-dev/vmctl/internal/reconcile"
	"github.com/nvidia-dev/vmctl/internal/vmd"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

// powerExecutor adapts authenticated BMC requests to the same application
// operations used by the CLI, preserving typed snapshots and error causes.
type powerExecutor struct {
	factory        RuntimeFactory
	stderr         io.Writer
	priority       *reconcile.BackgroundPriority
	requestMonitor func(string, vmdconfig.VMDConfig)
}

var _ vmd.PowerExecutor = powerExecutor{}

func (e powerExecutor) Inspect(ctx context.Context, directory, target string, config vmdconfig.VMDConfig) (domain.Machine, error) {
	return e.withRuntime(ctx, directory, config, func(ctx context.Context, machines MachineService) (MachineResponse, error) {
		inspect := machines.InspectExact
		if inspect == nil {
			inspect = machines.Inspect
		}
		if inspect == nil {
			return MachineResponse{}, unavailableMachineOperation("inspect")
		}
		return inspect(ctx, MachineTargetRequest{Target: target})
	})
}

func (e powerExecutor) Apply(ctx context.Context, directory, target, action string, config vmdconfig.VMDConfig) error {
	var change func(context.Context, MachineService) (MachineResponse, error)
	switch action {
	case "On", "ForceOn":
		change = func(ctx context.Context, machines MachineService) (MachineResponse, error) {
			if machines.Start == nil {
				return MachineResponse{}, unavailableMachineOperation("start")
			}
			return machines.Start(ctx, StartMachineRequest{Target: target})
		}
	case "GracefulShutdown":
		change = func(ctx context.Context, machines MachineService) (MachineResponse, error) {
			if machines.Stop == nil {
				return MachineResponse{}, unavailableMachineOperation("stop")
			}
			return machines.Stop(ctx, MachineTargetRequest{Target: target})
		}
	case "ForceOff":
		change = func(ctx context.Context, machines MachineService) (MachineResponse, error) {
			if machines.Kill == nil {
				return MachineResponse{}, unavailableMachineOperation("kill")
			}
			return machines.Kill(ctx, MachineTargetRequest{Target: target})
		}
	case "GracefulRestart", "ForceRestart", "PowerCycle", "ACPowerCycle":
		change = func(ctx context.Context, machines MachineService) (MachineResponse, error) {
			if machines.Restart == nil {
				return MachineResponse{}, unavailableMachineOperation("restart")
			}
			return machines.Restart(ctx, RestartMachineRequest{
				Target: target, Force: action != "GracefulRestart",
			})
		}
	default:
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "BMC power action is not supported"}
	}
	_, err := e.withRuntime(ctx, directory, config, change)
	return err
}

func (e powerExecutor) withRuntime(ctx context.Context, directory string, config vmdconfig.VMDConfig, operation func(context.Context, MachineService) (MachineResponse, error)) (_ domain.Machine, returnErr error) {
	if e.factory == nil {
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power application runtime is unavailable"}
	}
	defer func() {
		if returnErr != nil {
			returnErr = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power operation could not be completed", Cause: returnErr, CauseSensitive: true}
		}
	}()
	config = normalizedVMDConfig(config)
	if err := config.Validate(); err != nil {
		return domain.Machine{}, err
	}
	e.priority.NotifyForeground(directory)
	defer func() {
		e.priority.NotifyForeground(directory)
		if e.requestMonitor != nil {
			e.requestMonitor(directory, config)
		}
	}()
	ctx, cancel := context.WithTimeout(ctx, config.ActionTimeout)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return domain.Machine{}, err
	}
	stderr := e.stderr
	if stderr == nil {
		stderr = io.Discard
	}
	logger, err := logging.New(stderr, config.LogLevel)
	if err != nil {
		return domain.Machine{}, err
	}
	environment := os.Environ()
	ctx = invocation.WithProcessState(logging.WithLogger(ctx, logger), directory, environment)
	runtime, err := e.factory(ctx, Scope{
		StateDir: directory, WorkingDir: directory, Environment: environment,
		DaemonRequest: true, VMDConfig: config,
		Stdin: strings.NewReader(""), Stdout: io.Discard, Stderr: stderr,
	})
	if err != nil {
		return domain.Machine{}, err
	}
	defer func() {
		if runtime.Close != nil {
			if closeErr := runtime.Close(); closeErr != nil {
				cleanup := &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power application runtime could not be closed", Cause: closeErr}
				returnErr = errors.Join(returnErr, cleanup)
			}
		}
	}()
	if err := ctx.Err(); err != nil {
		return domain.Machine{}, err
	}
	response, err := operation(ctx, runtime.Machines)
	return response.Machine, err
}
