// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"context"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/equipmentbridge"
)

// ServeEquipmentBridge exposes only the machine selected by the authenticated
// vm command. No guest BMC credentials or machine selectors arrive on the socket.
func (s MachineService) ServeEquipmentBridge(ctx context.Context, target, socket, device string) error {
	return equipmentbridge.Serve(ctx, socket, device, target, bridgePower{s})
}

type bridgePower struct {
	machines MachineService
}

func (p bridgePower) Inspect(ctx context.Context, target string) (domain.Machine, error) {
	if p.machines.Inspect == nil {
		return domain.Machine{}, unavailableMachineOperation("inspect")
	}
	resp, err := p.machines.Inspect(ctx, MachineTargetRequest{Target: target})
	m := resp.Machine
	if err != nil || m.Runtime == nil || m.Runtime.Phase != domain.RuntimeRunning {
		return m, err
	}
	// A saved "running" state alone is not proof that this VM still owns
	// its process. Reject a dead process or a reused PID until reconciliation.
	if p.machines.ObserveRuntime == nil {
		return domain.Machine{}, unavailableMachineOperation("observe power")
	}
	observed, alive, err := p.machines.ObserveRuntime(ctx, m)
	if err != nil {
		return domain.Machine{}, err
	}
	saved := domain.ProcessIdentity{PID: m.Runtime.PID, StartTime: m.Runtime.ProcessStartTime, HostBootID: m.Runtime.HostBootID}
	if !alive || !observed.Complete() || observed != saved {
		return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "EquipmentBridge could not verify the running machine", Fields: []diagnostic.Field{{Label: "machine", Value: m.ID}}}
	}
	return m, nil
}

func (p bridgePower) Apply(ctx context.Context, id, action string) error {
	change, err := machinePowerAction(id, action)
	if err != nil {
		return err
	}
	_, err = change(ctx, p.machines)
	return err
}
