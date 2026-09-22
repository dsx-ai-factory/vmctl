// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package model implements the device's directed host-to-chip power policy.
package model

import (
	"context"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type Controller struct{ Chip device.ChipPower }

// HostEvent runs on the native attachment's worker. VM identity, current power
// state, serialization and authorization belong to vmd.
func (c Controller) HostEvent(ctx context.Context, event device.HostEvent) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if c.Chip == nil {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "power controller requires a chip power handle"}
	}
	switch event {
	case device.HostPowerOn, device.HostReset:
		return c.Chip.EnsureOn(ctx)
	default:
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "power controller received an unsupported host event"}
	}
}
