// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"encoding/binary"
	"errors"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/management"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type managementRegisters struct {
	values map[uint64]uint64
	err    error
}

func (r managementRegisters) Read(offset uint64) (uint64, error) { return r.values[offset], r.err }
func (r managementRegisters) Write(uint64, uint64) error         { return r.err }

func TestManagementBackendDiagnostics(t *testing.T) {
	rig := newRig(t)
	if _, err := NewManagementBackend(nil, nil); err == nil || err.Error() != "Device management backend requires state and a server BAR" {
		t.Fatalf("missing dependency: %v", err)
	}
	if _, err := NewManagementBackend(rig.store, managementRegisters{}); err == nil || err.Error() != "Device management BAR has the wrong interface" {
		t.Fatalf("wrong interface: %v", err)
	}
	wire := management.NewFrame(1, make([]byte, management.MailboxSize))
	binary.BigEndian.PutUint16(wire[24:], 0x0804)
	binary.BigEndian.PutUint16(wire[28:], 0x9034)
	wire[30], wire[31] = 1, 1
	binary.BigEndian.PutUint16(wire[40:], 0x1805)
	values := map[uint64]uint64{
		management.Identity: management.Signature,
		management.State:    1,
		management.Caller:   uint64(control.Host),
		management.Result:   256 + uint64(device.SendQueued),
	}
	for i := 0; i < len(wire); i += 8 {
		values[management.Input+uint64(i)] = binary.LittleEndian.Uint64(wire[i:])
	}
	backend, err := NewManagementBackend(rig.store, managementRegisters{values: values})
	if err != nil {
		t.Fatal(err)
	}
	if err := backend.Step(t.Context()); err == nil || err.Error() != "Device management response could not be queued\n  system error: transport result 257" {
		t.Fatalf("truncated transport status: %v", err)
	}
	values[management.Caller] = 256 + uint64(control.DPU)
	if err := backend.Step(t.Context()); err == nil || err.Error() != "Device management request or caller is invalid" {
		t.Fatalf("invalid caller: %v", err)
	}
	values[management.State] = 2
	if err := backend.Step(t.Context()); err == nil || err.Error() != "Device management server is not ready" {
		t.Fatalf("invalid state: %v", err)
	}
	cause := errors.New("BAR unavailable")
	backend.registers = managementRegisters{err: cause}
	if err := backend.Step(t.Context()); !errors.Is(err, cause) {
		t.Fatalf("lost BAR failure: %v", err)
	}
}
