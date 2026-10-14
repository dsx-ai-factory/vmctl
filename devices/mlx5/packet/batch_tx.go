// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

// submitBatch snapshots guest memory once, validates the entire batch before
// sending, and reports the consumed prefix. The guest retains the remainder
// when the peer transport is full. Each Ethernet frame is still one datagram.
func (b *BAR) submitBatch(value uint64) error {
	b.batchTXResult = uint64(device.SendInvalid) << 32
	if value != 1 || b.memory == nil || b.batchTXAddress == 0 || b.batchTXAddress > ^uint64(0)-BatchSize {
		return nil
	}
	if b.batchTX == nil {
		b.batchTX = make([]byte, BatchSize)
	}
	if err := b.memory.Read(b.batchTXAddress, b.batchTX); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "mlx5 packet batch TX DMA failed", Cause: err}
	}
	count := int(binary.LittleEndian.Uint32(b.batchTX))
	if count < 1 || count > BatchCount || binary.LittleEndian.Uint32(b.batchTX[4:]) != 0 {
		return nil
	}
	var destinations [BatchCount]device.PeerID
	for i := 0; i < count; i++ {
		slot := b.batchTX[8+i*BatchSlotSize:]
		length, destination := binary.LittleEndian.Uint32(slot), binary.LittleEndian.Uint32(slot[4:])
		role, function := destination>>16, destination&0xffff
		if length < 14 || length > MaxFrame || role < 1 || role > 3 || function > 63 {
			return nil
		}
		destinations[i] = peerFor(b.peers, [...]string{"", "host", "dpu", "dpu-b"}[role])
		if destinations[i] == "" {
			b.batchTXResult = uint64(device.SendUnauthorized) << 32
			return nil
		}
	}
	for i := 0; i < count; i++ {
		slot := b.batchTX[8+i*BatchSlotSize:]
		length, destination := binary.LittleEndian.Uint32(slot), binary.LittleEndian.Uint32(slot[4:])
		b.txWire = encodeInto(b.txWire, uint16(destination&0xffff), slot[8:8+length])
		result := b.peers.TrySend(destinations[i], b.txWire)
		if result != device.SendQueued && result != device.SendDisconnected {
			b.batchTXResult = uint64(result)<<32 | uint64(i)
			return nil
		}
	}
	b.batchTXResult = uint64(device.SendQueued)<<32 | uint64(count)
	return nil
}
