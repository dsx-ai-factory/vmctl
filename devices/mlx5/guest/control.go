// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package guest implements the DPU backend and client for the device's control
// BAR. Firmware commands and Ethernet traffic still use the mlx5 client BAR.
package guest

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type Registers interface {
	Read(offset uint64) (uint64, error)
	Write(offset, value uint64) error
}

func failure(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Cause: cause}
}

func checkRole(registers Registers, server bool) error {
	id, err := registers.Read(control.Identity)
	if err != nil {
		return err
	}
	role, err := registers.Read(control.Attachment)
	if err != nil {
		return err
	}
	if id != control.Signature || (server && control.Role(role) != control.Server) || (!server && control.Role(role) != control.Host && control.Role(role) != control.DPU) {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "Device control BAR has the wrong interface or attachment role"}
	}
	return nil
}

func readWire(registers Registers, offset uint64) ([control.WireSize]byte, error) {
	var result [control.WireSize]byte
	for i := 0; i < len(result); i += 8 {
		value, err := registers.Read(offset + uint64(i))
		if err != nil {
			return result, err
		}
		binary.LittleEndian.PutUint64(result[i:i+8], value)
	}
	return result, nil
}

func writeWire(registers Registers, offset uint64, data [control.WireSize]byte) error {
	for i := 0; i < len(data); i += 8 {
		if err := registers.Write(offset+uint64(i), binary.LittleEndian.Uint64(data[i:i+8])); err != nil {
			return err
		}
	}
	return nil
}

// Backend retains an applied response while an output queue is full. Retrying
// transport must not apply a persistent mode change a second time.
type Backend struct {
	Management *ManagementBackend
	store      *control.Store
	registers  Registers
	pending    bool
	request    control.Request
	role       control.Role
	response   control.Response
}

func NewBackend(store *control.Store, registers Registers) (*Backend, error) {
	if store == nil || registers == nil {
		return nil, failure("Device backend requires state and a server control BAR", nil)
	}
	if err := checkRole(registers, true); err != nil {
		return nil, err
	}
	return &Backend{store: store, registers: registers}, nil
}

func (b *Backend) Step(ctx context.Context) error {
	if b.Management != nil {
		if err := b.Management.Step(ctx); err != nil {
			return err
		}
	}
	state, err := b.registers.Read(control.State)
	if err != nil {
		return err
	}
	if state == control.Idle {
		b.pending = false
		return nil
	}
	if state != control.Ready {
		return failure("Device server control mailbox is not ready", nil)
	}
	caller, err := b.registers.Read(control.Caller)
	if err != nil {
		return err
	}
	wire, err := readWire(b.registers, control.Input)
	if err != nil {
		return err
	}
	request, valid := control.DecodeRequest(wire[:])
	role := control.Role(caller)
	if !valid || (role != control.Host && role != control.DPU) {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "Device server received an invalid control request or caller"}
	}
	if !b.pending || b.request != request || b.role != role {
		response, err := b.store.Handle(ctx, role, request)
		if err != nil {
			return err
		}
		b.pending, b.request, b.role, b.response = true, request, role, response
	}
	if err := writeWire(b.registers, control.Output, b.response.Encode()); err != nil {
		return err
	}
	if err := b.registers.Write(control.Doorbell, control.Submit); err != nil {
		return err
	}
	result, err := b.registers.Read(control.Result)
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
		return failure("Device control response could not be queued", fmt.Errorf("transport result %d", result))
	}
}

func (b *Backend) Run(ctx context.Context) error {
	timer := time.NewTicker(5 * time.Millisecond)
	defer timer.Stop()
	for {
		if err := b.Step(ctx); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// Exchange submits one command. A timeout after submission has an uncertain
// outcome: query state after recovery before deciding whether to retry a change.
func Exchange(ctx context.Context, registers Registers, request control.Request) (control.Response, error) {
	if err := ctx.Err(); err != nil {
		return control.Response{}, &diagnostic.Error{Code: diagnostic.CodeTimeout, Summary: "Device control request was canceled before submission", Cause: err}
	}
	if err := checkRole(registers, false); err != nil {
		return control.Response{}, err
	}
	state, err := registers.Read(control.State)
	if err != nil {
		return control.Response{}, err
	}
	if state != control.Idle {
		return control.Response{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "Device client control mailbox is busy", Hint: "finish the outstanding request or reset its client function before issuing another command"}
	}
	if err := writeWire(registers, control.Input, request.Encode()); err != nil {
		return control.Response{}, err
	}
	if err := registers.Write(control.Doorbell, control.Submit); err != nil {
		return control.Response{}, err
	}
	timer := time.NewTicker(5 * time.Millisecond)
	defer timer.Stop()
	for {
		state, err := registers.Read(control.State)
		if err != nil {
			return control.Response{}, err
		}
		switch state {
		case control.Ready:
			wire, err := readWire(registers, control.Output)
			if err != nil {
				return control.Response{}, err
			}
			response, valid := control.DecodeResponse(wire[:])
			if !valid || response.ID != request.ID || response.Operation != request.Operation {
				return control.Response{}, &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "Device control response does not match the request"}
			}
			if err := registers.Write(control.Doorbell, control.Acknowledge); err != nil {
				return control.Response{}, err
			}
			return response, nil
		case control.Fault:
			result, err := registers.Read(control.Result)
			if err != nil {
				return control.Response{}, err
			}
			if err := registers.Write(control.Doorbell, control.Acknowledge); err != nil {
				return control.Response{}, err
			}
			return control.Response{}, failure("Device control request could not be queued", fmt.Errorf("transport result %d", result))
		case control.Busy:
		default:
			return control.Response{}, failure("Device client control mailbox lost the request", nil)
		}
		select {
		case <-ctx.Done():
			return control.Response{}, &diagnostic.Error{Code: diagnostic.CodeTimeout, Summary: "Device control request did not complete", Hint: "query device state after recovery; a submitted change may already have been applied", Cause: errors.Join(ctx.Err(), registers.Write(control.Doorbell, control.Abandon))}
		case <-timer.C:
		}
	}
}
