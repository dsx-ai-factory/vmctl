// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"encoding/binary"
	"errors"
	"fmt"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type PacketPort interface {
	ReadFrame() ([]byte, bool, error)
	WriteFrame([]byte) (bool, error)
	Close() error
}

// PacketBuffers transfers packet payloads without per-word MMIO. Registers
// retain ownership, routing, completion status and backpressure semantics.
type PacketBuffers interface {
	ReadPacket([]byte) error
	WritePacket([]byte) error
}

type PacketBatchBuffers interface {
	ReadPacketBatch() ([]byte, error)
}

type PacketTXBatchBuffers interface{ WritePacketBatch([]byte) error }

type PacketBackend struct {
	txBatchBuffers    PacketTXBatchBuffers
	txBatch           []byte
	txCount, txCursor int
	more              bool // bounded work made progress; drain before rearming interrupts
	batchBuffers      PacketBatchBuffers
	batch             []byte
	batchNext         int
	buffers           PacketBuffers
	open              func(role, function uint16) (PacketPort, error)
	registers         Registers
	ports             map[uint64]PacketPort
	pending           []byte
	destination       uint64
	order             []uint64
	hostCapacity      uint16
	rxBlocked         uint64
	ready             map[uint64]bool // nil drains all sources on initial startup
}

func NewPacketBackend(registers Registers, open func(role, function uint16) (PacketPort, error)) (*PacketBackend, error) {
	return newPacketBackend(registers, open, 0)
}
func NewConfiguredPacketBackend(registers Registers, c control.Configuration, open func(role, function uint16) (PacketPort, error)) (*PacketBackend, error) {
	return newPacketBackend(registers, open, c.Effective.Functions()+1)
}
func newPacketBackend(registers Registers, open func(role, function uint16) (PacketPort, error), hostFunctions uint16) (*PacketBackend, error) {
	id, err := registers.Read(packet.Identity)
	if err != nil {
		return nil, err
	}
	if id != packet.Signature {
		return nil, failure("Device packet BAR has the wrong interface", nil)
	}
	counts, err := registers.Read(packet.FunctionCounts)
	if err != nil {
		return nil, err
	}
	if counts>>32 != 0 || counts&0xffff == 0 || counts&0xffff > 64 || counts>>16 == 0 || counts>>16 > 64 {
		return nil, failure("Device packet function counts are invalid", nil)
	}
	hostCapacity := uint16(counts & 0xffff)
	if hostFunctions != 0 {
		if uint64(hostFunctions) > counts&0xffff {
			return nil, failure("Device configuration exceeds packet capacity", nil)
		}
		counts = counts & ^uint64(0xffff) | uint64(hostFunctions)
	}
	secondary, err := registers.Read(packet.SecondaryFunctions)
	if err != nil {
		return nil, err
	}
	if secondary > 64 {
		return nil, failure("Device secondary packet function count is invalid", nil)
	}
	counts |= secondary << 32
	b := &PacketBackend{registers: registers, ports: make(map[uint64]PacketPort), open: open, hostCapacity: hostCapacity}
	if provider, ok := registers.(interface{ PacketBuffers() PacketBuffers }); ok {
		b.buffers = provider.PacketBuffers()
	}
	if provider, ok := registers.(interface{ PacketBatchBuffers() PacketBatchBuffers }); ok {
		b.batchBuffers = provider.PacketBatchBuffers()
	}
	if provider, ok := registers.(interface{ PacketTXBatchBuffers() PacketTXBatchBuffers }); ok {
		b.txBatchBuffers = provider.PacketTXBatchBuffers()
	}
	for role := uint16(1); role <= 3; role++ {
		count := uint16((counts >> ((role - 1) * 16)) & 0xffff)
		for function := uint16(0); function < count; function++ {
			port, err := open(role, function)
			if err != nil {
				return nil, errors.Join(err, b.Close())
			}
			id := uint64(role)<<16 | uint64(function)
			b.ports[id] = port
			b.order = append(b.order, id)
		}
	}
	return b, nil
}

func (b *PacketBackend) Close() error {
	var result error
	for _, role := range []uint64{1, 2, 3} {
		for fn := uint64(0); fn < 64; fn++ {
			id := role<<16 | fn
			if port := b.ports[id]; port != nil {
				result = errors.Join(result, port.Close())
				delete(b.ports, id)
			}
		}
	}
	return result
}

func (b *PacketBackend) Step() error {
	b.more = false
	b.rxBlocked = 0
	if b.batchBuffers != nil {
		if err := b.receiveBatch(); err != nil {
			return err
		}
	} else if err := b.receiveSingle(); err != nil {
		return err
	}
	if b.txBatchBuffers != nil {
		return b.transmitBatch()
	}
	for _, id := range b.order {
		if len(b.pending) == 0 {
			if b.ready != nil && !b.ready[id] {
				continue
			}
			frame, ok, err := b.ports[id].ReadFrame()
			if err != nil {
				return err
			}
			if !ok {
				continue
			}
			if len(frame) < 14 || len(frame) > packet.MaxFrame {
				continue
			}
			b.pending = frame
			b.destination = id
		}
		if b.buffers != nil {
			if err := b.buffers.WritePacket(b.pending); err != nil {
				return err
			}
		} else {
			padded := make([]byte, (len(b.pending)+7)&^7)
			copy(padded, b.pending)
			for offset := 0; offset < len(padded); offset += 8 {
				if err := b.registers.Write(packet.TXData+uint64(offset), binary.LittleEndian.Uint64(padded[offset:])); err != nil {
					return err
				}
			}
		}
		for _, write := range [][2]uint64{{packet.TXLength, uint64(len(b.pending))}, {packet.TXDestination, b.destination}, {packet.TXSubmit, 1}} {
			if err := b.registers.Write(write[0], write[1]); err != nil {
				return err
			}
		}
		result, err := b.registers.Read(packet.TXResult)
		if err != nil {
			return err
		}
		switch result {
		case uint64(device.SendQueued), uint64(device.SendDisconnected):
			b.pending = nil
			b.more = true
		case uint64(device.SendFull):
			return nil
		default:
			return failure("Device packet could not be queued", fmt.Errorf("transport result %d", result))
		}
	}
	return nil
}

// SetHostFunctions creates/removes only TAPs implemented by effective firmware
// settings. Closing a TAP also drops queued frames addressed to that function.
func (b *PacketBackend) SetHostFunctions(count uint16) error {
	if count < 1 || count > b.hostCapacity {
		return failure("Device host function count is invalid", nil)
	}
	for fn := uint16(0); fn < b.hostCapacity; fn++ {
		id := uint64(1)<<16 | uint64(fn)
		if fn >= count {
			if port := b.ports[id]; port != nil {
				if err := port.Close(); err != nil {
					return err
				}
				delete(b.ports, id)
			}
			if b.destination == id {
				b.pending = nil
			}
		} else if b.ports[id] == nil {
			port, err := b.open(1, fn)
			if err != nil {
				return err
			}
			b.ports[id] = port
		}
	}
	b.order = nil
	for role := uint64(1); role <= 3; role++ {
		for fn := uint64(0); fn < 64; fn++ {
			id := role<<16 | fn
			if b.ports[id] != nil {
				b.order = append(b.order, id)
			}
		}
	}
	return nil
}

func (b *PacketBackend) receiveSingle() error {
	processed := 0
	for range 16 {
		length, err := b.registers.Read(packet.RXLength)
		if err != nil {
			return err
		}
		if length == 0 {
			break
		}
		origin, err := b.registers.Read(packet.RXOrigin)
		if err != nil {
			return err
		}
		if length < 14 || length > packet.MaxFrame {
			return failure("Device packet length is invalid", nil)
		}
		port := b.ports[origin]
		if port != nil {
			frame := make([]byte, (int(length)+7)&^7)
			if b.buffers != nil {
				if err := b.buffers.ReadPacket(frame[:length]); err != nil {
					return err
				}
			} else {
				for offset := 0; offset < len(frame); offset += 8 {
					value, err := b.registers.Read(packet.RXData + uint64(offset))
					if err != nil {
						return err
					}
					binary.LittleEndian.PutUint64(frame[offset:], value)
				}
			}
			accepted, err := port.WriteFrame(frame[:length])
			if err != nil {
				return err
			}
			if !accepted {
				b.rxBlocked = origin
				break
			}
		}
		if err := b.registers.Write(packet.RXAck, 1); err != nil {
			return err
		}
		processed++
	}
	b.more = processed == 16
	return nil
}
