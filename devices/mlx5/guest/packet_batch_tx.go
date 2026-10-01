// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"encoding/binary"
	"fmt"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

func (b *PacketBackend) transmitBatch() error {
	if b.txBatch == nil {
		b.txBatch = make([]byte, packet.BatchSize)
	}
	// Configuration can remove a port while a previous batch is backpressured.
	kept := 0
	for i := 0; i < b.txCount; i++ {
		slot := b.txBatch[8+i*packet.BatchSlotSize : 8+(i+1)*packet.BatchSlotSize]
		if b.ports[uint64(binary.LittleEndian.Uint32(slot[4:]))] != nil {
			copy(b.txBatch[8+kept*packet.BatchSlotSize:], slot)
			kept++
		}
	}
	b.txCount = kept
	misses := 0
	for attempts := 0; b.txCount < packet.BatchCount && misses < len(b.order) && attempts < packet.BatchCount*len(b.order); attempts++ {
		b.txCursor %= len(b.order)
		id := b.order[b.txCursor]
		b.txCursor++
		if b.ready != nil && !b.ready[id] {
			misses++
			continue
		}
		frame, ok, err := b.ports[id].ReadFrame()
		if err != nil {
			return err
		}
		if !ok {
			misses++
			continue
		}
		if len(frame) < 14 || len(frame) > packet.MaxFrame {
			misses++
			continue
		}
		misses = 0
		slot := b.txBatch[8+b.txCount*packet.BatchSlotSize:]
		binary.LittleEndian.PutUint32(slot, uint32(len(frame))) // #nosec G115 -- The frame length is checked above against 14..MaxFrame.
		binary.LittleEndian.PutUint32(slot[4:], uint32(id))     // #nosec G115 -- Port IDs combine role 1..3 with a uint16 function.
		copy(slot[8:], frame)
		b.txCount++
	}
	if b.txCount == 0 {
		return nil
	}
	binary.LittleEndian.PutUint32(b.txBatch, uint32(b.txCount)) // #nosec G115 -- txCount is maintained between zero and BatchCount (16).
	if err := b.txBatchBuffers.WritePacketBatch(b.txBatch); err != nil {
		return err
	}
	if err := b.registers.Write(packet.BatchTXSubmit, 1); err != nil {
		return err
	}
	result, err := b.registers.Read(packet.BatchTXResult)
	if err != nil {
		return err
	}
	consumed, status := int(uint32(result&0xffffffff)), result>>32
	if consumed > b.txCount || (status != uint64(device.SendQueued) && status != uint64(device.SendFull)) || (status == uint64(device.SendQueued) && consumed != b.txCount) || (status == uint64(device.SendFull) && consumed == b.txCount) {
		return failure("Device packet batch completion is invalid", fmt.Errorf("transport result %#x for %d frames", result, b.txCount))
	}
	b.txCount -= consumed
	copy(b.txBatch[8:], b.txBatch[8+consumed*packet.BatchSlotSize:8+(consumed+b.txCount)*packet.BatchSlotSize])
	if status == uint64(device.SendQueued) {
		b.more = true
	}
	return nil
}
