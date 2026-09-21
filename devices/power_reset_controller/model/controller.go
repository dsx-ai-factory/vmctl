// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package model implements a directed host-to-chip power policy. The caller
// runs it outside either guest's QEMU lifetime and supplies scoped capabilities.
package model

import (
	"context"
	"strconv"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type Controller struct {
	Host device.MachineObserver
	Chip device.PowerControl
}

// Run ensures that the chip is running after a host start or system reset.
// Initial observation of a powered-on host also reconciles the chip once. A
// subsequent chip shutdown is left alone until another qualifying host event.
//
// activationID is a nonempty, unique identity for this controller activation,
// assigned by its owner. It distinguishes deliberate startup reconciliation
// from event replay; transport reconnection must not create a new activation.
// All failures are returned to the owner for reporting once and retry policy.
func (c Controller) Run(ctx context.Context, activationID string) (returnErr error) {
	if activationID == "" || c.Host == nil || c.Chip == nil {
		return failure(diagnostic.CodeInvalidInput, "power controller requires an activation identity, a host observer, and chip power control", nil)
	}
	attachment := c.Host.ID()
	if attachment == "" {
		return failure(diagnostic.CodeInvalidInput, "power controller host attachment has no identity", nil)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	stream, err := c.Host.Observe(ctx)
	if err != nil {
		return failure(diagnostic.CodeUnavailable, "power controller cannot observe its host", err)
	}
	if stream == nil {
		return failure(diagnostic.CodeInternal, "power controller received no host lifecycle stream", nil)
	}
	defer func() {
		if err := stream.Close(); err != nil {
			cleanup := failure(diagnostic.CodeUnavailable, "power controller cannot close its host observation", err)
			if returnErr == nil {
				returnErr = cleanup
			} else {
				returnErr = diagnostic.WithRelated(returnErr, cleanup)
			}
		}
	}()
	var previous device.LifecycleEvent
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		event, err := stream.Next(ctx)
		if err != nil {
			return failure(diagnostic.CodeUnavailable, "power controller host observation ended", err)
		}
		if err := validate(event); err != nil {
			return err
		}
		initial := previous.Revision == 0
		if initial && event.Kind != device.LifecycleSnapshot {
			return failure(diagnostic.CodeCorrupt, "power controller host observation must begin with a snapshot", nil)
		}
		if event.Revision <= previous.Revision {
			// Providers can replay events after reconnecting. An old start or
			// reset must not undo a chip shutdown that happened afterward.
			continue
		}
		previous = event
		requestID := "event/" + string(attachment) + "/" + strconv.FormatUint(event.Revision, 10)
		if initial {
			if event.Power != device.MachinePowerOn && event.Power != device.MachinePowerPaused {
				continue
			}
			requestID = "reconcile/" + activationID
		} else if event.Kind != device.LifecycleStarted && event.Kind != device.LifecycleReset {
			continue
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		operation, err := c.Chip.EnsureOn(ctx, requestID)
		if err != nil {
			return failure(diagnostic.CodeUnavailable, "power controller cannot request chip power-on", err)
		}
		if operation == nil {
			return failure(diagnostic.CodeInternal, "power controller received no chip power operation", nil)
		}
		if err := operation.Wait(ctx); err != nil {
			return failure(diagnostic.CodeUnavailable, "power controller chip power-on did not complete", err)
		}
	}
}

func validate(event device.LifecycleEvent) error {
	if event.Revision == 0 {
		return failure(diagnostic.CodeCorrupt, "power controller received a lifecycle event without a revision", nil)
	}
	switch event.Power {
	case device.MachinePowerUnknown, device.MachinePowerOff, device.MachinePowerOn, device.MachinePowerPaused:
	default:
		return failure(diagnostic.CodeCorrupt, "power controller received an unknown machine power state", nil)
	}
	valid := false
	switch event.Kind {
	case device.LifecycleSnapshot:
		valid = true
	case device.LifecycleStarted, device.LifecycleReset:
		valid = event.Power == device.MachinePowerOn || event.Power == device.MachinePowerPaused
	case device.LifecycleStopped:
		valid = event.Power == device.MachinePowerOff
	case device.LifecyclePaused:
		valid = event.Power == device.MachinePowerPaused
	case device.LifecycleResumed:
		valid = event.Power == device.MachinePowerOn
	default:
		return failure(diagnostic.CodeCorrupt, "power controller received an unknown lifecycle event", nil)
	}
	if !valid {
		return failure(diagnostic.CodeCorrupt, "power controller received inconsistent lifecycle state", nil)
	}
	return nil
}

func failure(code diagnostic.Code, summary string, cause error) error {
	if underlying := diagnostic.Primary(cause); underlying != nil {
		code = underlying.Code
	}
	return &diagnostic.Error{Code: code, Summary: summary, Cause: cause}
}
