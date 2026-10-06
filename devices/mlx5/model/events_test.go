// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"sync/atomic"
	"testing"

	"github.com/nvidia-dev/vmctl/pkg/device"
)

type eventCount struct{ calls atomic.Int64 }

func (n *eventCount) Notify() { n.calls.Add(1) }

type tracedMemory struct {
	device.Memory
	reads []uint64
}

func (m *tracedMemory) Read(address uint64, data []byte) error {
	m.reads = append(m.reads, address)
	return m.Memory.Read(address, data)
}

func TestIdleEventsAndIRQDoNotProbeSendQueues(t *testing.T) {
	m, mem, _ := packetFixture(t)
	trace := &tracedMemory{Memory: mem}
	m.memory = trace
	n := &eventCount{}
	m.SetNotifier(n)
	for range 10 {
		if err := m.HandleEvents(); err != nil {
			t.Fatal(err)
		}
		m.MSIXPending()
	}
	if len(trace.reads) != 0 || n.calls.Load() != 0 {
		t.Fatalf("idle activity: DMA reads=%v notifications=%d", trace.reads, n.calls.Load())
	}
}

func TestSQDoorbellValidatesUARAndSupportsBlueFlameHalves(t *testing.T) {
	for _, offset := range []uint64{0x2800, 0x2900, 0x2a00, 0x2b00, 0x2c00, 0x2d00, 0x2e00, 0x2f00} {
		m, mem, _ := packetFixture(t)
		trace := &tracedMemory{Memory: mem}
		m.memory = trace
		var db [8]byte
		binary.BigEndian.PutUint32(db[4:], 1<<8|1)
		for _, invalid := range []uint64{0x3800, offset + 8} {
			if err := m.Write(invalid, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
				t.Fatal(err)
			}
		}
		if err := m.HandleEvents(); err != nil {
			t.Fatal(err)
		}
		if len(trace.reads) != 0 {
			t.Fatalf("unowned/non-header write performed DMA: %v", trace.reads)
		}
		if err := m.Write(offset, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
			t.Fatal(err)
		}
		if len(trace.reads) != 0 {
			t.Fatal("doorbell performed DMA outside event dispatch")
		}
		if err := m.HandleEvents(); err != nil {
			t.Fatal(err)
		}
		if len(trace.reads) != 1 || trace.reads[0] != 0x30014 {
			t.Fatalf("doorbell %x reads=%v", offset, trace.reads)
		}
	}
}

func TestSQCompletionBackpressureRechecksOnlyBlockedQueue(t *testing.T) {
	m, mem, _ := packetFixture(t)
	t.Cleanup(m.Reset)
	sq := m.objects[resourceKey{0x904, 1}]
	wqe := mem.data[0x50000:0x50040]
	binary.BigEndian.PutUint32(wqe[4:], 1<<8|1) // internal NOP
	wqe[11] = 8
	binary.BigEndian.PutUint32(mem.data[0x30014:], 1)
	m.cqs[1].producer = 4
	n := &eventCount{}
	m.SetNotifier(n)
	ringSend(t, m, 1)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	trace := &tracedMemory{Memory: mem}
	m.memory = trace
	n.calls.Store(0)
	for range 3 {
		if err := m.HandleEvents(); err != nil {
			t.Fatal(err)
		}
	}
	if len(trace.reads) != 6 || n.calls.Load() != 0 || sq.consumer != 0 {
		t.Fatalf("blocked CQ retry: reads=%v notifications=%d consumer=%d", trace.reads, n.calls.Load(), sq.consumer)
	}
	binary.BigEndian.PutUint32(mem.data[0x30000:], 4)
	var arm [8]byte
	binary.BigEndian.PutUint32(arm[:], 4)
	binary.BigEndian.PutUint32(arm[4:], 1)
	if err := m.Write(0x2020, binary.LittleEndian.Uint64(arm[:]), 8); err != nil {
		t.Fatal(err)
	}
	if n.calls.Load() != 1 {
		t.Fatalf("CQ rearm did not wake blocked send: %d", n.calls.Load())
	}
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if sq.consumer != 1 || m.cqs[1].producer != 5 {
		t.Fatal("CQ capacity did not resume the send")
	}
}

func TestResetRevokesQueuedSendWork(t *testing.T) {
	m, mem, _ := packetFixture(t)
	ringSend(t, m, 1)
	m.Reset()
	trace := &tracedMemory{Memory: mem}
	m.memory = trace
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(trace.reads) != 0 {
		t.Fatalf("reset dispatched stale work: %v", trace.reads)
	}
}
