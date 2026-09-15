// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/lifecycle"
)

type ListMachines func(context.Context, ListMachinesRequest) (ListMachinesResponse, error)
type CloneMachine func(context.Context, CloneMachineRequest) (MachineResponse, error)
type StartMachine func(context.Context, StartMachineRequest) (MachineResponse, error)
type ChangeMachineState func(context.Context, MachineTargetRequest) (MachineResponse, error)
type RestartMachine func(context.Context, RestartMachineRequest) (MachineResponse, error)
type DestroyMachines func(context.Context, DestroyMachinesRequest) (DestroyMachinesResponse, error)

type ListResolvedMachines func(context.Context) ([]domain.Machine, error)
type ObserveMachineDisk func(context.Context, domain.Machine) (domain.MachineDisk, error)
type CloneResolvedMachine func(context.Context, lifecycle.CloneRequest) (domain.Machine, error)
type StartResolvedMachine func(context.Context, string, ...backend.StartOptions) (domain.Machine, error)
type ChangeResolvedMachineState func(context.Context, string) (domain.Machine, error)
type RestartResolvedMachine func(context.Context, string, bool) (domain.Machine, error)
type DestroyResolvedMachine func(context.Context, lifecycle.DestructionRequest) (domain.Machine, error)

type ListMachinesRequest struct {
	ObserveDisks bool
}

type ListMachinesResponse struct {
	Machines []domain.Machine
}

type CloneMachineRequest struct {
	Source string
	Name   string
}

type StartMachineRequest struct {
	Target           string
	WaitForCloudInit bool
	Accelerator      string
}

type MachineTargetRequest struct {
	Target string
}

type RestartMachineRequest struct {
	Target string
	Force  bool
}

type DestroyMachinesRequest struct {
	Targets []string
	Force   bool
}

type MachineResponse struct {
	Machine domain.Machine
}

type DestroyMachinesResponse struct {
	Machines []domain.Machine
}

func (s machineApplication) list(ctx context.Context, request ListMachinesRequest) (ListMachinesResponse, error) {
	if s.config.RequestReconcile == nil {
		if err := reconcileRuntimeState(ctx, s.config.Reconcile, s.config.VMDConfig); err != nil {
			return ListMachinesResponse{}, err
		}
	}
	if s.config.ListResolved == nil {
		return ListMachinesResponse{}, unavailableMachineOperation("list")
	}
	machines, err := s.config.ListResolved(ctx)
	if err != nil {
		return ListMachinesResponse{}, err
	}
	if s.config.RequestReconcile != nil {
		s.config.RequestReconcile()
	}
	if request.ObserveDisks && len(machines) != 0 {
		if s.config.ObserveDisk == nil {
			return ListMachinesResponse{}, unavailableMachineOperation("observe disks while listing")
		}
		observationCtx, cancel := context.WithTimeout(ctx, s.config.VMDConfig.RuntimeObservationTimeout)
		defer cancel()
		for index := range machines {
			if machines[index].DiskPath == "" {
				continue
			}
			observation, err := s.config.ObserveDisk(observationCtx, machines[index])
			if err != nil {
				return ListMachinesResponse{}, err
			}
			machines[index].Disk = &observation
		}
	}
	return ListMachinesResponse{Machines: machines}, nil
}

func (s machineApplication) clone(ctx context.Context, request CloneMachineRequest) (MachineResponse, error) {
	if err := reconcileRuntimeState(ctx, s.config.Reconcile, s.config.VMDConfig); err != nil {
		return MachineResponse{}, err
	}
	if s.config.CloneResolved == nil {
		return MachineResponse{}, unavailableMachineOperation("clone")
	}
	opCtx, cancel := context.WithTimeout(ctx, s.config.VMDConfig.DiskCloneTimeout)
	defer cancel()
	machine, err := s.config.CloneResolved(opCtx, lifecycle.CloneRequest{Source: request.Source, Name: request.Name})
	if err != nil {
		return MachineResponse{}, err
	}
	return MachineResponse{Machine: machine}, nil
}

func (s machineApplication) start(ctx context.Context, request StartMachineRequest) (MachineResponse, error) {
	if s.config.StartResolved == nil {
		return MachineResponse{}, unavailableMachineOperation("start")
	}
	accelerator, err := acceleratorPolicy(request.Accelerator)
	if err != nil {
		return MachineResponse{}, err
	}
	return s.transition(ctx, request.Target, func(opCtx context.Context) (domain.Machine, error) {
		return s.config.StartResolved(opCtx, request.Target, backend.StartOptions{
			WaitForCloudInit: request.WaitForCloudInit, Accelerator: accelerator,
		})
	})
}

func (s machineApplication) stop(ctx context.Context, request MachineTargetRequest) (MachineResponse, error) {
	return s.changeState(ctx, "stop", request.Target, s.config.StopResolved)
}

func (s machineApplication) detachConfigDrive(ctx context.Context, request MachineTargetRequest) (MachineResponse, error) {
	return s.changeState(ctx, "detach configuration drive", request.Target, s.config.DetachConfigDriveResolved)
}

func (s machineApplication) kill(ctx context.Context, request MachineTargetRequest) (MachineResponse, error) {
	if s.config.KillResolved == nil {
		return MachineResponse{}, unavailableMachineOperation("kill")
	}
	// Force must reach the machine claim before reconciliation can resume a
	// pending graceful restart. The lifecycle service observes the target there.
	return s.executeTransition(ctx, func(opCtx context.Context) (domain.Machine, error) {
		return s.config.KillResolved(opCtx, request.Target)
	})
}

func (s machineApplication) freeze(ctx context.Context, request MachineTargetRequest) (MachineResponse, error) {
	return s.changeState(ctx, "freeze", request.Target, s.config.FreezeResolved)
}

func (s machineApplication) unfreeze(ctx context.Context, request MachineTargetRequest) (MachineResponse, error) {
	return s.changeState(ctx, "unfreeze", request.Target, s.config.UnfreezeResolved)
}

func (s machineApplication) changeState(ctx context.Context, operation, target string, change ChangeResolvedMachineState) (MachineResponse, error) {
	if change == nil {
		return MachineResponse{}, unavailableMachineOperation(operation)
	}
	return s.transition(ctx, target, func(opCtx context.Context) (domain.Machine, error) {
		return change(opCtx, target)
	})
}

func (s machineApplication) transition(ctx context.Context, target string, change func(context.Context) (domain.Machine, error)) (MachineResponse, error) {
	if err := s.reconcileForTarget(ctx, target); err != nil {
		return MachineResponse{}, err
	}
	return s.executeTransition(ctx, change)
}

func (s machineApplication) reconcileForTarget(ctx context.Context, target string) error {
	if s.config.ReconcileMachine != nil {
		if s.config.ResolveMachine == nil {
			return unavailableMachineOperation("resolve reconciliation target")
		}
		machine, err := s.config.ResolveMachine(ctx, target)
		if err != nil {
			return err
		}
		target = machine.ID
		return reconcileExactRuntimeState(ctx, s.config.ReconcileMachine, target, s.config.VMDConfig)
	}
	return reconcileRuntimeState(ctx, s.config.Reconcile, s.config.VMDConfig)
}

func (s machineApplication) executeTransition(ctx context.Context, change func(context.Context) (domain.Machine, error)) (MachineResponse, error) {
	opCtx, cancel := context.WithTimeout(ctx, s.config.VMDConfig.ActionTimeout)
	defer cancel()
	machine, err := change(opCtx)
	if err != nil {
		return MachineResponse{}, err
	}
	return MachineResponse{Machine: machine}, nil
}

func (s machineApplication) restart(ctx context.Context, request RestartMachineRequest) (MachineResponse, error) {
	if !request.Force {
		if err := s.reconcileForTarget(ctx, request.Target); err != nil {
			return MachineResponse{}, err
		}
	}
	if s.config.RestartResolved == nil {
		return MachineResponse{}, unavailableMachineOperation("restart")
	}
	opCtx, cancel := context.WithTimeout(ctx, s.config.VMDConfig.ActionTimeout)
	defer cancel()
	machine, err := s.config.RestartResolved(opCtx, request.Target, request.Force)
	if err != nil {
		return MachineResponse{}, err
	}
	return MachineResponse{Machine: machine}, nil
}

func (s machineApplication) destroy(ctx context.Context, request DestroyMachinesRequest) (DestroyMachinesResponse, error) {
	if err := reconcileRuntimeState(ctx, s.config.Reconcile, s.config.VMDConfig); err != nil {
		return DestroyMachinesResponse{}, err
	}
	if s.config.DestroyResolved == nil {
		return DestroyMachinesResponse{}, unavailableMachineOperation("destroy")
	}
	response := DestroyMachinesResponse{Machines: make([]domain.Machine, 0, len(request.Targets))}
	for _, target := range request.Targets {
		opCtx, cancel := context.WithTimeout(ctx, s.config.VMDConfig.ActionTimeout)
		machine, err := s.config.DestroyResolved(opCtx, lifecycle.DestructionRequest{
			Target: target, Force: request.Force, RemovePublications: request.Force,
		})
		cancel()
		if err != nil {
			return response, err
		}
		response.Machines = append(response.Machines, machine)
	}
	return response, nil
}

func unavailableMachineOperation(operation string) error {
	return &diagnostic.Error{
		Code: diagnostic.CodeUnavailable, Summary: "machine operation is unavailable",
		Fields: []diagnostic.Field{{Label: "operation", Value: operation}},
	}
}
