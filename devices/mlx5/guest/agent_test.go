// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"context"
	"errors"
	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/firmware"
	"reflect"
	"testing"
)

type snapshotRegisters map[uint64]uint64

func (r snapshotRegisters) Read(offset uint64) (uint64, error) { return r[offset], nil }
func (r snapshotRegisters) Write(uint64, uint64) error         { return errors.New("snapshot is read only") }
func TestAgentUsesEffectiveStateOnBootAndGenerationChange(t *testing.T) {
	packets, _, _, _ := packetRig(t)
	registers := snapshotRegisters{firmware.Identity: firmware.Signature, firmware.State: 1, firmware.Generation: 7, firmware.Mode: 2, firmware.SavedPCI: control.PCISettings{SRIOV: true, VFs: 1}.Word(), firmware.EffectivePCI: control.PCISettings{SRIOV: true, VFs: 2}.Word()}
	var applied []uint16
	agent := Agent{Configuration: registers, Packets: packets, Apply: func(_ context.Context, c control.Configuration) error {
		applied = append(applied, c.Effective.Functions())
		return nil
	}}
	for range 2 {
		if err := agent.Step(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(applied, []uint16{2}) || len(packets.ports) != 4 {
		t.Fatal("saved settings became effective before reset")
	}
	registers[firmware.Generation] = 8
	registers[firmware.EffectivePCI] = control.PCISettings{SRIOV: true, VFs: 1}.Word()
	if err := agent.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(applied, []uint16{2, 1}) || len(packets.ports) != 3 {
		t.Fatal("reset did not reconcile TAPs")
	}
	registers[firmware.State] = 0
	if err := agent.Step(t.Context()); !errors.Is(err, ErrDeviceNotReady) {
		t.Fatalf("missing authority: %v", err)
	}
	if len(applied) != 2 {
		t.Fatal("applied defaults while unavailable")
	}
}

func TestAgentRetriesFailedApplyWithoutRecordingSuccess(t *testing.T) {
	packets, _, _, _ := packetRig(t)
	registers := snapshotRegisters{firmware.Identity: firmware.Signature, firmware.State: 1, firmware.Generation: 1, firmware.Mode: 2}
	expected := errors.New("network configuration failed")
	a := Agent{Configuration: registers, Packets: packets, Apply: func(context.Context, control.Configuration) error { return expected }}
	if err := a.Step(t.Context()); !errors.Is(err, expected) || a.applied != 0 {
		t.Fatalf("failed apply: %v generation=%d", err, a.applied)
	}
	a.Apply = nil
	if err := a.Step(t.Context()); err != nil || a.applied != 1 {
		t.Fatalf("retry: %v generation=%d", err, a.applied)
	}
}
