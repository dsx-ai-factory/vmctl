// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
	"github.com/NVIDIA/vmctl/pkg/device"
)

// A device reads its chip's power generation with the chip's power state,
// from the machine it was authorized for under that machine's claim.
func TestControlDeviceReportsTheChipPowerGeneration(t *testing.T) {
	for _, test := range []struct {
		name    string
		machine domain.Machine
		want    device.ChipState
	}{
		{"running chip", domain.Machine{ID: "chip", State: domain.MachineRunning, PowerGeneration: 7,
			Runtime: &domain.Runtime{Generation: "launch", Phase: domain.RuntimeRunning}},
			device.ChipState{Power: "on", Generation: "launch", PowerGeneration: 7}},
		{"stopped chip", domain.Machine{ID: "chip", State: domain.MachineStopped, PowerGeneration: 9},
			device.ChipState{Power: "off", PowerGeneration: 9}},
		{"chip in transition", domain.Machine{ID: "chip", State: domain.MachineStopped, PowerGeneration: 10,
			Runtime: &domain.Runtime{Generation: "next", Phase: domain.RuntimePrepared}},
			device.ChipState{Power: "transitioning", Generation: "next", PowerGeneration: 10}},
		{"chip never powered", domain.Machine{ID: "chip", State: domain.MachineStopped},
			device.ChipState{Power: "off"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			authorized := false
			executor := powerExecutor{factory: func(context.Context, Scope) (Runtime, error) {
				return Runtime{useDeviceMachine: func(ctx context.Context, target string, authorize func(context.Context) error, action string, use func(context.Context, domain.Machine) error) (domain.Machine, error) {
					if target != "chip" || action != "observe_state" {
						t.Fatalf("target %q action %q", target, action)
					}
					if err := authorize(ctx); err != nil {
						return domain.Machine{}, err
					}
					return test.machine, use(ctx, test.machine)
				}}, nil
			}}
			got, console, err := executor.ControlDevice(t.Context(), t.TempDir(), "chip", "observe_state",
				func(context.Context) error { authorized = true; return nil }, vmdconfig.Default())
			if err != nil || console != nil || !authorized || got != test.want {
				t.Fatalf("state = %+v authorized=%v console=%v error=%v, want %+v", got, authorized, console, err, test.want)
			}
		})
	}
}
