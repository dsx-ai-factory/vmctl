// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"net/netip"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/network"
)

const (
	machineNetworkAttachTimeout = 30 * time.Second
	machineNetworkDetachTimeout = 2 * time.Minute
)

type AttachMachineNetwork func(context.Context, AttachMachineNetworkRequest) (MachineResponse, error)
type CheckMachineNetworkDetach func(context.Context, CheckMachineNetworkDetachRequest) (CheckMachineNetworkDetachResponse, error)
type DetachMachineNetwork func(context.Context, DetachMachineNetworkRequest) (MachineResponse, error)

type AttachResolvedMachineNetwork func(context.Context, string, domain.MachineNIC) (domain.Machine, error)
type DetachResolvedMachineNetwork func(context.Context, string, string, bool) (domain.Machine, error)
type MachineNetworkDetachRequiresRestart func(context.Context, string, string) (bool, error)

type AttachMachineNetworkRequest struct {
	Network string
	Target  string
	IP      string
	MAC     string
}

type CheckMachineNetworkDetachRequest struct {
	Network string
	Target  string
}

type CheckMachineNetworkDetachResponse struct {
	Network         domain.Network
	Machine         domain.Machine
	RequiresRestart bool
}

type DetachMachineNetworkRequest struct {
	Network string
	Target  string
	Force   bool
}

func (s machineApplication) attachNetwork(ctx context.Context, request AttachMachineNetworkRequest) (MachineResponse, error) {
	if err := reconcileRuntimeState(ctx, s.config.Reconcile); err != nil {
		return MachineResponse{}, err
	}
	resolvedNetwork, machine, err := s.resolveNetworkAndMachine(ctx, request.Network, request.Target)
	if err != nil {
		return MachineResponse{}, err
	}
	nic := domain.MachineNIC{
		NetworkID: resolvedNetwork.ID, NetworkName: resolvedNetwork.Name,
		MAC: network.MACForAttachment(machine.ID, resolvedNetwork.ID),
	}
	if request.IP != "" {
		prefix, parseErr := netip.ParsePrefix(request.IP)
		if parseErr != nil {
			return MachineResponse{}, &diagnostic.Error{
				Code: diagnostic.CodeInvalidInput, Summary: "IP address is invalid",
				Fields: []diagnostic.Field{{Label: "option", Value: "--ip"}, {Label: "received value", Value: request.IP}, {Label: "expected format", Value: "CIDR notation, such as 10.80.0.12/24"}}, Cause: parseErr,
			}
		}
		nic.IP = prefix.String()
	}
	if request.MAC != "" {
		nic.MAC, err = requestedMAC(request.MAC, machine.ID)
		if err != nil {
			return MachineResponse{}, err
		}
	}
	if s.config.AttachNetworkResolved == nil {
		return MachineResponse{}, unavailableMachineOperation("attach network")
	}
	opCtx, cancel := context.WithTimeout(ctx, machineNetworkAttachTimeout)
	defer cancel()
	updated, err := s.config.AttachNetworkResolved(opCtx, machine.ID, nic)
	if err != nil {
		return MachineResponse{}, err
	}
	return MachineResponse{Machine: updated}, nil
}

func (s machineApplication) checkDetachNetwork(ctx context.Context, request CheckMachineNetworkDetachRequest) (CheckMachineNetworkDetachResponse, error) {
	if err := reconcileRuntimeState(ctx, s.config.Reconcile); err != nil {
		return CheckMachineNetworkDetachResponse{}, err
	}
	resolvedNetwork, machine, err := s.resolveNetworkAndMachine(ctx, request.Network, request.Target)
	if err != nil {
		return CheckMachineNetworkDetachResponse{}, err
	}
	if s.config.DetachRequiresRestart == nil {
		return CheckMachineNetworkDetachResponse{}, unavailableMachineOperation("check network detach")
	}
	restart, err := s.config.DetachRequiresRestart(ctx, machine.ID, resolvedNetwork.ID)
	if err != nil {
		return CheckMachineNetworkDetachResponse{}, err
	}
	return CheckMachineNetworkDetachResponse{Network: resolvedNetwork, Machine: machine, RequiresRestart: restart}, nil
}

func (s machineApplication) detachNetwork(ctx context.Context, request DetachMachineNetworkRequest) (MachineResponse, error) {
	if err := reconcileRuntimeState(ctx, s.config.Reconcile); err != nil {
		return MachineResponse{}, err
	}
	if s.config.ResolveNetwork == nil || s.config.DetachNetworkResolved == nil {
		return MachineResponse{}, unavailableMachineOperation("detach network")
	}
	resolvedNetwork, err := s.config.ResolveNetwork(ctx, request.Network)
	if err != nil {
		return MachineResponse{}, err
	}
	opCtx, cancel := context.WithTimeout(ctx, machineNetworkDetachTimeout)
	defer cancel()
	updated, err := s.config.DetachNetworkResolved(opCtx, request.Target, resolvedNetwork.ID, request.Force)
	if err != nil {
		return MachineResponse{}, err
	}
	return MachineResponse{Machine: updated}, nil
}

func (s machineApplication) resolveNetworkAndMachine(ctx context.Context, networkTarget, machineTarget string) (domain.Network, domain.Machine, error) {
	if s.config.ResolveNetwork == nil || s.config.ResolveMachine == nil {
		return domain.Network{}, domain.Machine{}, unavailableMachineOperation("resolve network attachment")
	}
	resolvedNetwork, err := s.config.ResolveNetwork(ctx, networkTarget)
	if err != nil {
		return domain.Network{}, domain.Machine{}, err
	}
	machine, err := s.config.ResolveMachine(ctx, machineTarget)
	if err != nil {
		return domain.Network{}, domain.Machine{}, err
	}
	return resolvedNetwork, machine, nil
}
