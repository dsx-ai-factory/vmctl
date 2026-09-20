// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"context"
	"encoding/binary"
	"fmt"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/management"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

// ManagementBackend serializes MFT requests with the custom control backend.
// A queued response is retained so transport backpressure never reapplies a write.
type ManagementBackend struct {
	store             *control.Store
	registers         Registers
	pending           bool
	role              control.Role
	request, response management.Frame
}

func NewManagementBackend(store *control.Store, registers Registers) (*ManagementBackend, error) {
	if store == nil || registers == nil {
		return nil, failure("Device management backend requires state and a server BAR", nil)
	}
	id, err := registers.Read(management.Identity)
	if err != nil {
		return nil, err
	}
	if id != management.Signature {
		return nil, failure("Device management BAR has the wrong interface", nil)
	}
	return &ManagementBackend{store: store, registers: registers}, nil
}
func (b *ManagementBackend) Step(ctx context.Context) error {
	state, err := b.registers.Read(management.State)
	if err != nil {
		return err
	}
	if state == 0 {
		b.pending = false
		return nil
	}
	if state != 1 {
		return failure("Device management server is not ready", nil)
	}
	caller, err := b.registers.Read(management.Caller)
	if err != nil {
		return err
	}
	role := control.Role(caller)
	var wire management.Frame
	for i := 0; i < len(wire); i += 8 {
		v, err := b.registers.Read(management.Input + uint64(i))
		if err != nil {
			return err
		}
		binary.LittleEndian.PutUint64(wire[i:], v)
	}
	request, valid := management.Decode(wire[:])
	if !valid || request.Reply() || role != control.Host && role != control.DPU {
		return failure("Device management request or caller is invalid", nil)
	}
	if !b.pending || b.request != request || b.role != role {
		response, err := management.Handle(ctx, b.store, role, request)
		if err != nil {
			return err
		}
		b.pending, b.role, b.request, b.response = true, role, request, response
	}
	for i := 0; i < len(b.response); i += 8 {
		if err := b.registers.Write(management.Output+uint64(i), binary.LittleEndian.Uint64(b.response[i:])); err != nil {
			return err
		}
	}
	if err := b.registers.Write(management.Doorbell, 1); err != nil {
		return err
	}
	result, err := b.registers.Read(management.Result)
	if err != nil {
		return err
	}
	switch result {
	case uint64(device.SendQueued):
		b.pending = false
		return nil
	case uint64(device.SendFull):
		return nil
	default:
		return failure("Device management response could not be queued", fmt.Errorf("transport result %d", result))
	}
}
