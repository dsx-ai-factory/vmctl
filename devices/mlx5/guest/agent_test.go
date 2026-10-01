// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/firmware"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"reflect"
	"sync/atomic"
	"testing"
	"time"
)

func TestAgentDrainsReadyTAPsBeforeInterruptRearm(t *testing.T) {
	packets, _, _, ports := packetRig(t)
	for range 32 {
		ports[1].rx = append(ports[1].rx, bytes.Repeat([]byte{1}, 100))
	}
	for range 7 {
		ports[2].rx = append(ports[2].rx, bytes.Repeat([]byte{2}, 100))
	}
	// The second source becomes ready after the last readiness poll.
	packets.ready = map[uint64]bool{1 << 16: true}
	stop := errors.New("idle wait reached")
	waits := 0
	a := Agent{Configuration: snapshotRegisters{firmware.State: 1, firmware.Generation: 1}, Packets: packets, applied: 1,
		Waiter: packetWaitFunc(func(context.Context, *PacketBackend) error {
			waits++
			if len(ports[1].rx) != 0 || len(ports[2].rx) != 0 {
				return errors.New("rearmed interrupts with known queued traffic")
			}
			return stop
		})}
	if err := a.Run(t.Context()); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if waits != 1 {
		t.Fatalf("idle wait count %d", waits)
	}
}

func TestAgentYieldsWhenPacketTransportIsFull(t *testing.T) {
	packets, _, server, ports := packetRig(t)
	ports[1].rx = append(ports[1].rx, bytes.Repeat([]byte{1}, 100))
	server.full = true
	stop := errors.New("capacity wait reached")
	a := Agent{Configuration: snapshotRegisters{firmware.State: 1, firmware.Generation: 1}, Packets: packets, applied: 1,
		Waiter: packetWaitFunc(func(context.Context, *PacketBackend) error { return stop })}
	if err := a.Run(t.Context()); !errors.Is(err, stop) {
		t.Fatal(err)
	}
	if packets.more || len(packets.pending) == 0 {
		t.Fatal("blocked transport did not retain packet and sleep")
	}
}

type snapshotRegisters map[uint64]uint64

const snapshotSerial = "VM00112233445566778899AABB"

func setSnapshotSerial(registers snapshotRegisters) {
	var data [32]byte
	copy(data[:], snapshotSerial)
	for offset := uint64(0); offset < uint64(len(data)); offset += 8 {
		registers[firmware.Serial+offset] = binary.LittleEndian.Uint64(data[offset:])
	}
}

func (r snapshotRegisters) Read(offset uint64) (uint64, error) { return r[offset], nil }
func (r snapshotRegisters) Write(uint64, uint64) error         { return errors.New("snapshot is read only") }
func TestAgentUsesEffectiveStateOnBootAndGenerationChange(t *testing.T) {
	packets, _, _, _ := packetRig(t)
	registers := snapshotRegisters{firmware.Identity: firmware.Signature, firmware.State: 1, firmware.DeviceID: 123, firmware.Generation: 7, firmware.Mode: 2, firmware.SavedPCI: control.PCISettings{SRIOV: true, VFs: 1}.Word(), firmware.EffectivePCI: control.PCISettings{SRIOV: true, VFs: 2}.Word()}
	setSnapshotSerial(registers)
	var applied []uint16
	agent := Agent{Configuration: registers, Packets: packets, Apply: func(_ context.Context, c control.Configuration) error {
		if c.Serial != snapshotSerial {
			t.Fatalf("agent received a different board identity: %q", c.Serial)
		}
		applied = append(applied, c.Effective.Functions())
		return nil
	}}
	for range 2 {
		if err := agent.Step(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if !reflect.DeepEqual(applied, []uint16{2}) || len(packets.ports) != 5 {
		t.Fatal("saved settings became effective before reset")
	}
	registers[firmware.Generation] = 8
	registers[firmware.EffectivePCI] = control.PCISettings{SRIOV: true, VFs: 1}.Word()
	if err := agent.Step(t.Context()); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(applied, []uint16{2, 1}) || len(packets.ports) != 4 {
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
	registers := snapshotRegisters{firmware.Identity: firmware.Signature, firmware.State: 1, firmware.DeviceID: 123, firmware.Generation: 1, firmware.Mode: 2}
	setSnapshotSerial(registers)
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

func TestSnapshotRejectsMissingMalformedOrUnpaddedSerial(t *testing.T) {
	for _, corrupt := range []func(snapshotRegisters){
		func(r snapshotRegisters) { r[firmware.Serial] = 0 },
		func(r snapshotRegisters) { r[firmware.Serial] ^= 0xff },
		func(r snapshotRegisters) { r[firmware.Serial+24] |= 1 << 16 },
	} {
		registers := snapshotRegisters{firmware.Identity: firmware.Signature, firmware.State: 1, firmware.DeviceID: 123, firmware.Generation: 1, firmware.Mode: 2}
		setSnapshotSerial(registers)
		corrupt(registers)
		if _, err := ReadConfiguration(registers); err == nil || err.Error() != "Device configuration snapshot is invalid" {
			t.Fatalf("invalid serial accepted: %v", err)
		}
	}
}

type countedRegisters struct {
	Registers
	reads atomic.Uint64
}

func (r *countedRegisters) Read(offset uint64) (uint64, error) {
	r.reads.Add(1)
	return r.Registers.Read(offset)
}

type packetWaitFunc func(context.Context, *PacketBackend) error

func (f packetWaitFunc) Wait(ctx context.Context, backend *PacketBackend) error {
	return f(ctx, backend)
}

func TestAgentPreservesArrivalDuringDrainThenSleeps(t *testing.T) {
	packets, _, _, _ := packetRig(t)
	bar := packets.registers.(packetRegisters).bar
	bar.HandleEvents()
	registers := snapshotRegisters{firmware.Identity: firmware.Signature, firmware.State: 1, firmware.DeviceID: 123, firmware.Generation: 1, firmware.Mode: 2}
	setSnapshotSerial(registers)
	configuration := &countedRegisters{Registers: registers}
	packetIO := &countedRegisters{Registers: packets.registers}
	packets.registers = packetIO
	sleeping := make(chan struct{})
	var waits int
	agent := Agent{Configuration: configuration, Packets: packets, Apply: func(context.Context, control.Configuration) error {
		bar.HandleEvents() // Firmware or packet event arrives during reconciliation.
		return nil
	}, Waiter: packetWaitFunc(func(ctx context.Context, _ *PacketBackend) error {
		waits++
		if waits == 1 {
			if !bar.IRQ() {
				return errors.New("drain acknowledged a concurrent arrival")
			}
			return nil // A level-triggered interrupt makes the next wait ready.
		}
		if waits != 2 || bar.IRQ() || bar.Read(packet.EventSequence, 8) != 2 {
			return errors.New("idle backend did not acknowledge its final event")
		}
		close(sleeping)
		<-ctx.Done()
		return ctx.Err()
	})}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- agent.Run(ctx) }()
	select {
	case <-sleeping:
	case err := <-done:
		t.Fatalf("agent did not reach interrupt wait: %v", err)
	case <-time.After(time.Second):
		t.Fatal("agent did not reach interrupt wait")
	}
	configReads, packetReads := configuration.reads.Load(), packetIO.reads.Load()
	select {
	case err := <-done:
		t.Fatalf("sleeping agent exited: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	if configuration.reads.Load() != configReads || packetIO.reads.Load() != packetReads {
		t.Fatal("idle backend inspected BARs without a wakeup")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
