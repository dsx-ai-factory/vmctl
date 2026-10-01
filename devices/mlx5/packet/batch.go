// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const (
	BatchCount    = 16
	BatchSlotSize = (8 + MaxFrame + 7) &^ 7
	BatchSize     = 8 + BatchCount*BatchSlotSize
)

// A batch has a little-endian count/reserved header followed by fixed slots:
// uint32 frame length, uint32 authenticated origin, then Ethernet bytes.
// Fetch retries the same staged batch until acknowledged. In particular, a DMA
// fault cannot discard the messages already removed from the peer transport.
func (b *BAR) fetchBatch(value uint64) error {
	b.batchResult = 0
	if value != 1 || b.memory == nil || b.batchAddress == 0 || b.batchAddress > ^uint64(0)-BatchSize {
		return nil
	}
	if !b.batchValid {
		if b.batch == nil {
			b.batch = make([]byte, BatchSize)
		}
		clear(b.batch)
		count := 0
		for count < BatchCount {
			b.poll()
			if b.rxLength == 0 {
				break
			}
			offset := 8 + count*BatchSlotSize
			binary.LittleEndian.PutUint32(b.batch[offset:], uint32(b.rxLength)) // #nosec G115 -- poll only stages frames accepted by decode, bounded by MaxFrame.
			binary.LittleEndian.PutUint32(b.batch[offset+4:], uint32(b.origin)) // #nosec G115 -- poll combines role 1..3 and a uint16 function into a 32-bit origin.
			copy(b.batch[offset+8:], b.rx[:b.rxLength])
			b.rxLength, b.origin = 0, 0
			count++
		}
		binary.LittleEndian.PutUint32(b.batch, uint32(count))
		b.batchValid = true
	}
	length := 8 + int(binary.LittleEndian.Uint32(b.batch))*BatchSlotSize
	if err := b.memory.Write(b.batchAddress, b.batch[:length]); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "mlx5 packet batch RX DMA failed", Cause: err}
	}
	b.batchResult = uint64(length)
	return nil
}
