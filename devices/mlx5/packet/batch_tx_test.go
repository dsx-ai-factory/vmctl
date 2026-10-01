// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package packet

import (
	"bytes"
	"encoding/binary"
	"errors"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

type limitedBatchPeers struct {
	peers
	limit int
}

func (p *limitedBatchPeers) TrySend(id device.PeerID, frame []byte) device.SendResult {
	if len(p.tx) >= p.limit {
		return device.SendFull
	}
	return p.peers.TrySend(id, frame)
}
func txBatchFixture() []byte {
	b := make([]byte, BatchSize)
	binary.LittleEndian.PutUint32(b, 3)
	for i := 0; i < 3; i++ {
		slot := b[8+i*BatchSlotSize:]
		binary.LittleEndian.PutUint32(slot, MaxFrame)
		binary.LittleEndian.PutUint32(slot[4:], uint32((i+1)<<16|i))
		copy(slot[8:], bytes.Repeat([]byte{byte(i + 1)}, MaxFrame))
	}
	return b
}
func TestTXBatchOneDMAAndConsumedPrefix(t *testing.T) {
	p := &limitedBatchPeers{peers: peers{members: []device.PeerInfo{{ID: "h", Port: "host"}, {ID: "d", Port: "dpu"}, {ID: "b", Port: "dpu-b"}}, result: device.SendQueued}, limit: 2}
	mem := &dmaMemory{tx: txBatchFixture()}
	b := NewDMABAR(p, mem)
	if err := b.WriteChecked(BatchTXAddress, 0x10000, 8); err != nil {
		t.Fatal(err)
	}
	if b.Read(BatchTXReady, 8) != 1 {
		t.Fatal("not ready")
	}
	if err := b.WriteChecked(BatchTXSubmit, 1, 8); err != nil {
		t.Fatal(err)
	}
	if mem.reads != 1 || len(p.tx) != 2 || b.Read(BatchTXResult, 8) != uint64(device.SendFull)<<32|2 {
		t.Fatal("partial completion lost")
	}
	for i, m := range p.tx {
		fn, frame, ok := decode(m.Data)
		if !ok || fn != uint16(i) || len(frame) != MaxFrame || frame[0] != byte(i+1) {
			t.Fatal("frame changed")
		}
	}
	// Retry only the suffix; accepted frames must never be retransmitted.
	copy(mem.tx[8:], mem.tx[8+2*BatchSlotSize:8+3*BatchSlotSize])
	binary.LittleEndian.PutUint32(mem.tx, 1)
	p.limit = 3
	if err := b.WriteChecked(BatchTXSubmit, 1, 8); err != nil {
		t.Fatal(err)
	}
	if len(p.tx) != 3 || p.tx[2].From != "b" || b.Read(BatchTXResult, 8) != uint64(device.SendQueued)<<32|1 {
		t.Fatal("suffix failed")
	}
	b.Reset()
	if b.Read(BatchTXReady, 8) != 0 || b.Read(BatchTXResult, 8) != 0 {
		t.Fatal("reset retained DMA")
	}
}
func TestTXBatchRejectsWholeInvalidSnapshotAndDMAFault(t *testing.T) {
	for _, mutate := range []func([]byte){func(b []byte) { b[0] = 17 }, func(b []byte) { b[4] = 1 }, func(b []byte) { binary.LittleEndian.PutUint32(b[8+2*BatchSlotSize:], MaxFrame+1) }, func(b []byte) { binary.LittleEndian.PutUint32(b[12+2*BatchSlotSize:], 4<<16) }} {
		p := &peers{members: []device.PeerInfo{{ID: "h", Port: "host"}, {ID: "d", Port: "dpu"}, {ID: "b", Port: "dpu-b"}}, result: device.SendQueued}
		mem := &dmaMemory{tx: txBatchFixture()}
		mutate(mem.tx)
		b := NewDMABAR(p, mem)
		b.batchTXAddress = 0x10000
		if err := b.WriteChecked(BatchTXSubmit, 1, 8); err != nil {
			t.Fatal(err)
		}
		if len(p.tx) != 0 || b.Read(BatchTXResult, 8) != uint64(device.SendInvalid)<<32 {
			t.Fatal("invalid batch partially sent")
		}
	}
	fault := errors.New("DMA fault")
	mem := &dmaMemory{fault: fault}
	b := NewDMABAR(&peers{}, mem)
	b.batchTXAddress = 0x10000
	if err := b.WriteChecked(BatchTXSubmit, 1, 8); !errors.Is(err, fault) {
		t.Fatalf("lost fault: %v", err)
	}
	b.batchTXAddress = ^uint64(0) - 10
	if err := b.WriteChecked(BatchTXSubmit, 1, 8); err != nil {
		t.Fatal(err)
	}
	if mem.reads != 1 {
		t.Fatal("overflow reached DMA")
	}
}
