// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"errors"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
)

func TestBridgePowerRejectsStaleProcess(t *testing.T) {
	saved := domain.Machine{ID: "test-id", State: domain.MachineRunning, Runtime: &domain.Runtime{PID: 17, ProcessStartTime: 9, HostBootID: "boot", Phase: domain.RuntimeRunning}}
	cause := errors.New("observer failed")
	for _, tc := range []struct {
		name  string
		pid   int
		alive bool
		err   error
	}{
		{"dead", 17, false, nil}, {"recycled", 18, true, nil}, {"observer error", 0, false, cause},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := bridgePower{MachineService{
				Inspect: func(context.Context, MachineTargetRequest) (MachineResponse, error) {
					return MachineResponse{Machine: saved}, nil
				},
				ObserveRuntime: func(context.Context, domain.Machine) (domain.ProcessIdentity, bool, error) {
					return domain.ProcessIdentity{PID: tc.pid, StartTime: 9, HostBootID: "boot"}, tc.alive, tc.err
				},
			}}
			if _, err := p.Inspect(t.Context(), saved.ID); err == nil || tc.err != nil && !errors.Is(err, cause) || tc.err == nil && err.Error() != "EquipmentBridge could not verify the running machine\n  machine: test-id" {
				t.Fatalf("got %v", err)
			}
		})
	}
}
