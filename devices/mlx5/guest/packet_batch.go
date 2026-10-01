// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
)

func validPacketBatch(data []byte) bool {
	if len(data) < 8 || binary.LittleEndian.Uint32(data[4:]) != 0 {
		return false
	}
	count := int(binary.LittleEndian.Uint32(data))
	if count > packet.BatchCount || len(data) != 8+count*packet.BatchSlotSize {
		return false
	}
	for i := 0; i < count; i++ {
		slot := data[8+i*packet.BatchSlotSize:]
		length, origin := binary.LittleEndian.Uint32(slot), binary.LittleEndian.Uint32(slot[4:])
		if length < 14 || length > packet.MaxFrame || origin>>16 < 1 || origin>>16 > 3 || origin&0xffff > 63 {
			return false
		}
	}
	return true
}

func (b *PacketBackend) receiveBatch() error {
	if b.batch == nil {
		data, err := b.batchBuffers.ReadPacketBatch()
		if err != nil {
			return err
		}
		if !validPacketBatch(data) {
			return failure("Device packet batch is invalid", nil)
		}
		b.batch, b.batchNext = data, 0
	}
	count := int(binary.LittleEndian.Uint32(b.batch))
	for b.batchNext < count {
		slot := b.batch[8+b.batchNext*packet.BatchSlotSize:]
		length, origin := binary.LittleEndian.Uint32(slot), uint64(binary.LittleEndian.Uint32(slot[4:]))
		if port := b.ports[origin]; port != nil {
			accepted, err := port.WriteFrame(slot[8 : 8+length])
			if err != nil {
				return err
			}
			if !accepted {
				b.rxBlocked = origin
				return nil
			}
		}
		b.batchNext++
	}
	if err := b.registers.Write(packet.BatchRXAck, 1); err != nil {
		return err
	}
	b.batch, b.batchNext = nil, 0
	b.more = count == packet.BatchCount
	return nil
}
