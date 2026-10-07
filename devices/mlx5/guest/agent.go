// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"log"
	"time"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/firmware"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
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
	identityID, err := bar.Read(firmware.DeviceID)
	if err != nil {
		return c, err
	}
	macWord, err := bar.Read(firmware.FactoryMAC)
	if err != nil {
		return c, err
	}
	for i := range c.BaseMAC {
		c.BaseMAC[i] = byte((macWord >> (8 * i)) & 255)
	}
	if macWord>>48 != 0 || (c.BaseMAC != ([6]byte{}) && !control.ValidFactoryMAC(c.BaseMAC)) {
		return c, failure("Device configuration snapshot is invalid", nil)
	}
	var serial [32]byte
	for offset := uint64(0); offset < uint64(len(serial)); offset += 8 {
		word, err := bar.Read(firmware.Serial + offset)
		if err != nil {
			return c, err
		}
		binary.LittleEndian.PutUint64(serial[offset:], word)
	}
	c.Serial = string(serial[:control.SerialLength])
	for _, value := range serial[control.SerialLength:] {
		if value != 0 {
			return control.Configuration{}, failure("Device configuration snapshot is invalid", nil)
		}
	}
	c.Generation, c.Mode = generation, control.Mode(mode&0xffffffff)
	var savedOK, effectiveOK bool
	c.Saved, savedOK = control.PCIFromWord(saved)
	c.Effective, effectiveOK = control.PCIFromWord(effective)
	if identityID == 0 || identityID > 0xffffffff || !control.ValidSerial(c.Serial) || generation >= 1<<63 || mode > 2 || !c.Mode.Valid() || !savedOK || !effectiveOK {
		return control.Configuration{}, failure("Device configuration snapshot is invalid", nil)
	}
	c.DeviceID = uint32(identityID)
	return c, nil
}

type PacketWaiter interface {
	Wait(context.Context, *PacketBackend) error
}

// Agent reconciles derived OS networking after querying the authoritative
// device, both on startup and whenever its committed generation changes.
type Agent struct {
	Configuration Registers
	Packets       *PacketBackend
	Apply         func(context.Context, control.Configuration) error
	Waiter        PacketWaiter
	applied       uint64
}

func (a *Agent) Step(ctx context.Context) error {
	if a.applied != 0 {
		state, err := a.Configuration.Read(firmware.State)
		if err != nil {
			return err
		}
		generation, err := a.Configuration.Read(firmware.Generation)
		if err != nil {
			return err
		}
		if state == 1 && generation == a.applied {
			return a.Packets.Step()
		}
	}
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
	if a.Waiter == nil {
		return failure("Device backend requires interrupt and TAP readiness", nil)
	}
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		sequence, err := a.Packets.registers.Read(packet.EventSequence)
		if err != nil {
			return err
		}
		keepDraining := false
		if err := a.Step(ctx); err != nil {
			if !errors.Is(err, ErrDeviceNotReady) {
				return err
			}
			// The authority's next publication wakes us. Never forward with
			// stale configuration or manufacture periodic recovery traffic.
			log.Printf("warning: %v", err)
		} else {
			keepDraining = a.Packets.more
		}
		if err := a.Packets.registers.Write(packet.EventAck, sequence); err != nil {
			return err
		}
		if keepDraining {
			// No interrupt rearm is needed to service already-known work.
			// Refresh all nonblocking TAP sources so a busy source cannot
			// starve one that became ready since the previous poll.
			a.Packets.ready = nil
			continue
		}
		if err := a.Waiter.Wait(ctx, a.Packets); err != nil {
			return err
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
