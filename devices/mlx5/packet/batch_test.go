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

func TestBatchDMAAtomicRetryOriginsAndContinuation(t *testing.T) {
	raw := &peers{members: []device.PeerInfo{{ID: "host", Port: "host"}, {ID: "dpu", Port: "dpu"}, {ID: "secondary", Port: "dpu-b"}}}
	frames := make([][]byte, BatchCount+1)
	for i := range frames {
		frames[i] = bytes.Repeat([]byte{byte(i + 1)}, MaxFrame)
		from := raw.members[i%3].ID
		raw.rx = append(raw.rx, device.Message{From: from, Data: encode(uint16(i), frames[i])})
	}
	memory := &dmaMemory{}
	b := NewDMABAR(raw, memory)
	write := func(off, value uint64) {
		t.Helper()
		if err := b.WriteChecked(off, value, 8); err != nil {
			t.Fatal(err)
		}
	}
	write(BatchRXAddress, 0x20000)
	if b.Read(BatchRXReady, 8) != 1 {
		t.Fatal("driver negotiation failed")
	}
	// The event callback can already hold the first frame before batch fetch.
	b.HandleEvents()
	fault := errors.New("injected batch DMA fault")
	memory.fault = fault
	if err := b.WriteChecked(BatchRXFetch, 1, 8); !errors.Is(err, fault) {
		t.Fatalf("lost DMA error: %v", err)
	}
	if b.Read(BatchRXResult, 8) != 0 || len(raw.rx) != 1 {
		t.Fatal("fault did not retain bounded staged batch")
	}
	memory.fault = nil
	write(BatchRXFetch, 1)
	if memory.writes != 2 || len(memory.rx) != BatchSize || b.Read(BatchRXResult, 8) != BatchSize {
		t.Fatal("batch did not use one DMA write per attempt")
	}
	if binary.LittleEndian.Uint32(memory.rx) != BatchCount {
		t.Fatal("batch count")
	}
	for i := 0; i < BatchCount; i++ {
		slot := memory.rx[8+i*BatchSlotSize:]
		if binary.LittleEndian.Uint32(slot) != MaxFrame || binary.LittleEndian.Uint32(slot[4:]) != uint32((i%3+1)<<16|i) || !bytes.Equal(slot[8:8+MaxFrame], frames[i]) {
			t.Fatalf("frame %d lost origin or payload", i)
		}
	}
	first := bytes.Clone(memory.rx)
	write(BatchRXFetch, 1)
	if !bytes.Equal(first, memory.rx) || len(raw.rx) != 1 {
		t.Fatal("retry consumed the next batch")
	}
	write(BatchRXAck, 1)
	write(BatchRXFetch, 1)
	if binary.LittleEndian.Uint32(memory.rx) != 1 || !bytes.Equal(memory.rx[16:16+MaxFrame], frames[BatchCount]) {
		t.Fatal("continuation lost final frame")
	}
	write(BatchRXAck, 1)
	write(BatchRXFetch, 1)
	if len(memory.rx) != 8 || binary.LittleEndian.Uint64(memory.rx) != 0 {
		t.Fatal("empty batch")
	}
	write(BatchRXAddress, ^uint64(0)-10)
	before := memory.writes
	write(BatchRXFetch, 1)
	if memory.writes != before || b.Read(BatchRXResult, 8) != 0 {
		t.Fatal("overflow reached DMA")
	}
	b.Reset()
	if b.Read(BatchRXReady, 8) != 0 || b.batchValid || b.Read(BatchRXResult, 8) != 0 {
		t.Fatal("reset retained batch state")
	}
}
