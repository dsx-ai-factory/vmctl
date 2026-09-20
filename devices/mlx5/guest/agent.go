// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"context"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/firmware"
)

var ErrDeviceNotReady = errors.New("device firmware is not ready")

// ReadConfiguration reads a device-latched snapshot. The OS owns no fallback
// state and never initializes or repairs the device's persistent storage.
func ReadConfiguration(bar Registers) (control.Configuration, error) {
	for range 8 {
		c, err := readConfiguration(bar)
		if err != nil {
			return c, err
		}
		generation, err := bar.Read(firmware.Generation)
		if err != nil {
			return control.Configuration{}, err
		}
		if generation == c.Generation {
			return c, nil
		}
	}
	return control.Configuration{}, failure("Device configuration is changing", ErrDeviceNotReady)
}
func readConfiguration(bar Registers) (control.Configuration, error) {
	var c control.Configuration
	identity, err := bar.Read(firmware.Identity)
	if err != nil {
		return c, err
	}
	if identity != firmware.Signature {
		return c, failure("Device configuration BAR has the wrong interface", nil)
	}
	state, err := bar.Read(firmware.State)
	if err != nil {
		return c, err
	}
	if state == 0 {
		return c, failure("Device configuration is unavailable", ErrDeviceNotReady)
	}
	if state != 1 {
		return c, failure("Device firmware authority failed", nil)
	}
	generation, err := bar.Read(firmware.Generation)
	if err != nil {
		return c, err
	}
	if generation == 0 {
		return c, failure("Device configuration is unavailable", ErrDeviceNotReady)
	}
	mode, err := bar.Read(firmware.Mode)
	if err != nil {
		return c, err
	}
	saved, err := bar.Read(firmware.SavedPCI)
	if err != nil {
		return c, err
	}
	effective, err := bar.Read(firmware.EffectivePCI)
	if err != nil {
		return c, err
	}
	c.Generation, c.Mode = generation, control.Mode(mode&0xffffffff)
	var savedOK, effectiveOK bool
	c.Saved, savedOK = control.PCIFromWord(saved)
	c.Effective, effectiveOK = control.PCIFromWord(effective)
	if generation >= 1<<63 || mode > 2 || !c.Mode.Valid() || !savedOK || !effectiveOK {
		return control.Configuration{}, failure("Device configuration snapshot is invalid", nil)
	}
	return c, nil
}

// Agent reconciles derived OS networking after querying the authoritative
// device, both on startup and whenever its committed generation changes.
type Agent struct {
	Configuration Registers
	Packets       *PacketBackend
	Apply         func(context.Context, control.Configuration) error
	applied       uint64
}

func (a *Agent) Step(ctx context.Context) error {
	c, err := ReadConfiguration(a.Configuration)
	if err != nil {
		return err
	}
	if c.Generation != a.applied {
		if err := a.Packets.SetHostFunctions(c.Effective.Functions() + 1); err != nil {
			return err
		}
		if a.Apply != nil {
			if err := a.Apply(ctx, c); err != nil {
				return err
			}
		}
		a.applied = c.Generation
		log.Printf("mlx5 networking reconciled generation=%d mode=%s saved_vfs=%d effective_vfs=%d", c.Generation, c.Mode, c.Saved.Functions(), c.Effective.Functions())
	}
	return a.Packets.Step()
}
func (a *Agent) Run(ctx context.Context) error {
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		err := a.Step(ctx)
		if err != nil {
			if !errors.Is(err, ErrDeviceNotReady) {
				return err
			}
			// Do not forward using stale configuration while the authority is absent.
			log.Printf("warning: %v", err)
			retry := time.NewTimer(time.Second)
			select {
			case <-ctx.Done():
				retry.Stop()
				return ctx.Err()
			case <-retry.C:
			}
			continue
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
		}
	}
}

func bridgeName(index uint16) string {
	if index == 0 {
		return "br-mlx5"
	}
	return fmt.Sprintf("br-mlx5-%d", index)
}

// WaitConfiguration is the startup probe. Only absence is retryable; an
// invalid interface or failed firmware authority is a terminal error.
func WaitConfiguration(ctx context.Context, bar Registers) (control.Configuration, error) {
	for {
		c, err := ReadConfiguration(bar)
		if err == nil {
			return c, nil
		}
		if !errors.Is(err, ErrDeviceNotReady) {
			return c, err
		}
		log.Printf("warning: %v", err)
		timer := time.NewTimer(time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return control.Configuration{}, ctx.Err()
		case <-timer.C:
		}
	}
}
