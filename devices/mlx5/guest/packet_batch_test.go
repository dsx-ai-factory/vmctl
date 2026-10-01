// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package guest

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"testing"
)

type batchTestIO struct {
	data        []byte
	reads, acks int
	fault       error
}

func (r *batchTestIO) ReadPacketBatch() ([]byte, error) { r.reads++; return r.data, r.fault }
func (r *batchTestIO) Read(off uint64) (uint64, error) {
	return 0, fmt.Errorf("unexpected per-frame MMIO read %#x", off)
}
func (r *batchTestIO) Write(off, value uint64) error {
	if off != packet.BatchRXAck || value != 1 {
		return fmt.Errorf("unexpected per-frame MMIO write %#x", off)
	}
	r.acks++
	return nil
}
func testBatch() []byte {
	data := make([]byte, 8+2*packet.BatchSlotSize)
	binary.LittleEndian.PutUint32(data, 2)
	for i, origin := range []uint32{2 << 16, 3 << 16} {
		o := 8 + i*packet.BatchSlotSize
		binary.LittleEndian.PutUint32(data[o:], 100)
		binary.LittleEndian.PutUint32(data[o+4:], origin)
		copy(data[o+8:], bytes.Repeat([]byte{byte(i + 1)}, 100))
	}
	return data
}
func TestBatchBackpressureDoesNotReplayOrAcknowledgeEarly(t *testing.T) {
	io := &batchTestIO{data: testBatch()}
	first, second := &framePort{}, &framePort{full: true}
	b := &PacketBackend{registers: io, batchBuffers: io, ports: map[uint64]PacketPort{2 << 16: first, 3 << 16: second}}
	if err := b.Step(); err != nil {
		t.Fatal(err)
	}
	if len(first.tx) != 1 || len(second.tx) != 0 || io.reads != 1 || io.acks != 0 || b.rxBlocked != 3<<16 {
		t.Fatal("backpressure failed")
	}
	second.full = false
	if err := b.Step(); err != nil {
		t.Fatal(err)
	}
	if len(first.tx) != 1 || len(second.tx) != 1 || io.reads != 1 || io.acks != 1 || b.batch != nil {
		t.Fatal("batch replayed or failed to acknowledge")
	}
	if !bytes.Equal(first.tx[0], bytes.Repeat([]byte{1}, 100)) || !bytes.Equal(second.tx[0], bytes.Repeat([]byte{2}, 100)) {
		t.Fatal("origins crossed")
	}
}
func TestBatchRejectsMalformedBeforeDelivery(t *testing.T) {
	for _, mutate := range []func([]byte) []byte{
		func(b []byte) []byte { return b[:7] },
		func(b []byte) []byte { b[4] = 1; return b },
		func(b []byte) []byte { b[0] = 17; return b },
		func(b []byte) []byte { return b[:len(b)-1] },
		func(b []byte) []byte {
			binary.LittleEndian.PutUint32(b[8+packet.BatchSlotSize:], packet.MaxFrame+1)
			return b
		},
		func(b []byte) []byte { binary.LittleEndian.PutUint32(b[12:], 4<<16); return b },
		func(b []byte) []byte { binary.LittleEndian.PutUint32(b[12:], 2<<16|64); return b },
	} {
		io := &batchTestIO{data: mutate(testBatch())}
		port := &framePort{}
		b := &PacketBackend{registers: io, batchBuffers: io, ports: map[uint64]PacketPort{2 << 16: port}}
		if err := b.Step(); err == nil || err.Error() != "Device packet batch is invalid" {
			t.Fatalf("unexpected error: %v", err)
		}
		if len(port.tx) != 0 || io.acks != 0 {
			t.Fatal("malformed batch partially delivered")
		}
	}
}
func TestBatchReadErrorPreservesCause(t *testing.T) {
	fault := errors.New("read fault")
	io := &batchTestIO{fault: fault}
	b := &PacketBackend{registers: io, batchBuffers: io}
	if err := b.Step(); !errors.Is(err, fault) {
		t.Fatalf("lost cause: %v", err)
	}
}
