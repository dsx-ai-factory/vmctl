// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package guest

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

type txBatchIO struct {
	data            []byte
	result          uint64
	writes, submits int
}

func (r *txBatchIO) WritePacketBatch(b []byte) error { r.data = bytes.Clone(b); r.writes++; return nil }
func (r *txBatchIO) Read(off uint64) (uint64, error) {
	if off != packet.BatchTXResult {
		return 0, fmt.Errorf("unexpected read %x", off)
	}
	return r.result, nil
}
func (r *txBatchIO) Write(off, v uint64) error {
	if off != packet.BatchTXSubmit || v != 1 {
		return fmt.Errorf("unexpected write %x", off)
	}
	r.submits++
	return nil
}
func TestTXBatchFairnessAndPartialCompletion(t *testing.T) {
	a, c := &framePort{}, &framePort{}
	for i := 0; i < 20; i++ {
		a.rx = append(a.rx, bytes.Repeat([]byte{byte(i + 1)}, 100))
		c.rx = append(c.rx, bytes.Repeat([]byte{byte(i + 51)}, 100))
	}
	io := &txBatchIO{result: uint64(device.SendFull)<<32 | 5}
	b := &PacketBackend{txBatchBuffers: io, registers: io, ports: map[uint64]PacketPort{2 << 16: a, 3 << 16: c}, order: []uint64{2 << 16, 3 << 16}}
	if err := b.transmitBatch(); err != nil {
		t.Fatal(err)
	}
	first := bytes.Clone(io.data)
	if b.txCount != 11 || io.writes != 1 || io.submits != 1 || b.more {
		t.Fatal("partial result not retained")
	}
	for i := 0; i < 16; i++ {
		if binary.LittleEndian.Uint32(first[12+i*packet.BatchSlotSize:]) != uint32((2+i%2)<<16) {
			t.Fatal("source starvation")
		}
	}
	io.result = uint64(device.SendQueued)<<32 | 16
	if err := b.transmitBatch(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(io.data[8:8+11*packet.BatchSlotSize], first[8+5*packet.BatchSlotSize:]) {
		t.Fatal("unaccepted suffix changed")
	}
	if b.txCount != 0 || !b.more {
		t.Fatal("failed to drain")
	}
}
func TestTXBatchRejectsInvalidCompletion(t *testing.T) {
	for _, result := range []uint64{uint64(device.SendQueued)<<32 | 2, uint64(device.SendQueued) << 32, uint64(device.SendFull)<<32 | 1, uint64(257)<<32 | 1} {
		io := &txBatchIO{result: result}
		p := &framePort{rx: [][]byte{make([]byte, 60)}}
		b := &PacketBackend{txBatchBuffers: io, registers: io, ports: map[uint64]PacketPort{2 << 16: p}, order: []uint64{2 << 16}}
		want := fmt.Sprintf("Device packet batch completion is invalid\n  system error: transport result %#x for 1 frames", result)
		if err := b.transmitBatch(); err == nil || err.Error() != want {
			t.Fatalf("completion %#x: got %v, want %q", result, err, want)
		}
	}
}
func TestTXBatchDropsRemovedPortWithoutSending(t *testing.T) {
	io := &txBatchIO{}
	data := make([]byte, packet.BatchSize)
	binary.LittleEndian.PutUint32(data[12:], 1<<16|3)
	b := &PacketBackend{txBatchBuffers: io, registers: io, txBatch: data, txCount: 1, ports: map[uint64]PacketPort{}}
	if err := b.transmitBatch(); err != nil {
		t.Fatal(err)
	}
	if io.writes != 0 || b.txCount != 0 {
		t.Fatal("removed port sent")
	}
}
