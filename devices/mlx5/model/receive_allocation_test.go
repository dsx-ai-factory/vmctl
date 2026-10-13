// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
)

func receiveAllocationFixture(tb testing.TB, size int, stride uint) (*Model, *memory, *nicObject, []byte) {
	tb.Helper()
	mem := &memory{data: make([]byte, 1<<20), writes: make([]uint64, 0, 32), failRead: ^uint64(0), failWrite: ^uint64(0)}
	m, err := New(mem)
	if err != nil {
		tb.Fatal(err)
	}
	key := make([]byte, 64)
	for name, value := range map[string]uint64{"pd": 1, "qpn": 0xffffff, "lr": 1, "lw": 1, "length64": 1, "mkey_7_0": 0x44} {
		set(key, "mkc", name, value)
	}
	m.mkeys[1] = key
	m.cqs[1] = &completionQueue{doorbell: 0x30000, ring: dmaRing{pages: []uint64{0x40000}, pageShift: 12, logSize: 2, logStride: 6}}
	rq := &nicObject{doorbell: 0x30004, context: make([]byte, 256), ring: dmaRing{pages: []uint64{0x50000}, pageShift: 12, logSize: 2, logStride: stride}}
	set(rq.context, "rqc", "cqn", 1)
	set(rq.context[48:], "wq", "pd", 1)
	frame := make([]byte, size)
	copy(frame, ethernetFrame())
	for i := 60; i < len(frame); i++ {
		frame[i] = byte(i & 255)
	}
	fragments := 1 << stride / 16
	for slot := 0; slot < 4; slot++ {
		cursor := 0
		for fragment := 0; fragment < fragments; fragment++ {
			n := (size - cursor) / (fragments - fragment)
			descriptor := mem.data[0x50000+(slot<<stride)+fragment*16:][:16]
			binary.BigEndian.PutUint32(descriptor, uint32(n))
			binary.BigEndian.PutUint32(descriptor[4:], 0x144)
			binary.BigEndian.PutUint64(descriptor[8:], 0x60000+uint64(cursor))
			cursor += n
		}
	}
	return m, mem, rq, frame
}

func receiveAllocationCycle(tb testing.TB, m *Model, mem *memory, rq *nicObject, frame, want []byte) {
	tb.Helper()
	mem.writes = mem.writes[:0]
	cq := m.cqs[1]
	before := cq.producer
	binary.BigEndian.PutUint32(mem.data[0x30000:], before&0xffff)
	binary.BigEndian.PutUint32(mem.data[0x30004:], (rq.consumer+1)&0xffff)
	consumed, err := m.receiveMetadata(rq, frame, 0xabcdef, 0xfedcba98)
	if err != nil || !consumed || cq.producer != before+1 {
		tb.Fatalf("receive consumed=%t producer=%d err=%v", consumed, cq.producer, err)
	}
	event := mem.data[0x40000+int(before&3)*64:][:64]
	if !bytes.Equal(mem.data[0x60000:0x60000+len(want)], want) || event[63] != 0x20|byte((before>>2)&1) || binary.BigEndian.Uint32(event[44:]) != uint32(len(want)) || binary.BigEndian.Uint32(event[36:]) != 0xfedcba98 || binary.BigEndian.Uint32(event[56:]) != 0xabcdef {
		tb.Fatal("DMA/completion mismatch")
	}
	end := len(mem.writes)
	address := uint64(0x40000 + int(before&3)*64)
	if end < 2 || mem.writes[end-2] != address || mem.writes[end-1] != address+63 {
		tb.Fatal("completion owner was not published last")
	}
}

func TestReceiveMetadataAllocation(t *testing.T) {
	for _, size := range []int{1500, 9000} {
		for _, stride := range []uint{4, 6, 8} {
			t.Run(fmt.Sprintf("size%d/stride%d", size, stride), func(t *testing.T) {
				m, mem, rq, frame := receiveAllocationFixture(t, size, stride)
				rq.consumer = 65534
				m.cqs[1].producer = 65534
				n := testing.AllocsPerRun(1000, func() { receiveAllocationCycle(t, m, mem, rq, frame, frame) })
				if n != 0 {
					t.Fatalf("receive + completion: %g allocations", n)
				}
			})
		}
	}
}
func BenchmarkReceiveMetadata(b *testing.B) {
	for _, size := range []int{1500, 9000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			m, mem, rq, frame := receiveAllocationFixture(b, size, 6)
			receiveAllocationCycle(b, m, mem, rq, frame, frame)
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				receiveAllocationCycle(b, m, mem, rq, frame, frame)
			}
		})
	}
}

func TestReceiveVLANAllocation(t *testing.T) {
	for _, size := range []int{1500, 9000} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m, mem, rq, want := receiveAllocationFixture(t, size, 6)
			frame := make([]byte, len(want)+4)
			copy(frame, want[:12])
			copy(frame[16:], want[12:])
			binary.BigEndian.PutUint16(frame[12:], 0x8100)
			binary.BigEndian.PutUint16(frame[14:], 0x123)
			original := bytes.Clone(frame)
			n := testing.AllocsPerRun(1000, func() {
				before := m.cqs[1].producer
				receiveAllocationCycle(t, m, mem, rq, frame, want)
				event := mem.data[0x40000+int(before&3)*64:][:64]
				if event[29]&1 == 0 || binary.BigEndian.Uint16(event[30:]) != 0x123 || !bytes.Equal(frame, original) {
					t.Fatal("VLAN CQE or borrowed input changed")
				}
			})
			if n != 0 {
				t.Fatalf("VLAN receive + completion: %g allocations", n)
			}
		})
	}
}

func TestRegisteredReceiveAllocation(t *testing.T) {
	m, mem, _, _, _, _, _, rqn, _ := ownedReceiveFixture(t)
	rq := m.objects[resourceKey{0x908, rqn}]
	for slot := 1; slot < 4; slot++ {
		copy(mem.data[0x52000+slot*16:][:16], mem.data[0x52000:0x52010])
	}
	frame := make([]byte, 1500)
	copy(frame, ethernetFrame())
	mem.writes = make([]uint64, 0, 16)
	n := testing.AllocsPerRun(1000, func() {
		mem.writes = mem.writes[:0]
		binary.BigEndian.PutUint32(mem.data[0x32000:], (rq.consumer+1)&0xffff)
		binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer&0xffff)
		if consumed, err := m.receiveMetadata(rq, frame, 0xabcdef, 0xfedcba98); err != nil || !consumed {
			t.Fatalf("registered receive %t %v", consumed, err)
		}
		if !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) || !bytes.Equal(mem.data[0x64000:0x64000+len(frame)-6], frame[6:]) {
			t.Fatal("registered receive crossed wrong physical pages")
		}
	})
	if n != 0 {
		t.Fatalf("registered receive + completion: %g allocations", n)
	}
}

func TestReceiveCompletionNotificationAllocation(t *testing.T) {
	m, mem, rq, frame := receiveAllocationFixture(t, 1500, 6)
	eq := &eventQueue{pages: []uint64{0x70000}, pageShift: 12, logSize: 2}
	m.eqs[0] = eq
	cq := m.cqs[1]
	n := testing.AllocsPerRun(1000, func() {
		mem.writes = mem.writes[:0]
		before := cq.producer
		cq.armed, cq.armConsumer = true, before
		eq.armed, eq.consumer = true, eq.producer
		binary.BigEndian.PutUint32(mem.data[0x30000:], before&0xffff)
		binary.BigEndian.PutUint32(mem.data[0x30004:], (rq.consumer+1)&0xffff)
		if consumed, err := m.receiveMetadata(rq, frame, 0xabcdef, 0xfedcba98); err != nil || !consumed {
			t.Fatalf("notified receive %t %v", consumed, err)
		}
		if cq.armed || eq.producer != before+1 || cq.producer != before+1 {
			t.Fatal("notification state")
		}
		cqa := uint64(0x40000 + int(before&3)*64)
		eqa := uint64(0x70000 + int(before&3)*64)
		end := len(mem.writes)
		if end < 4 || mem.writes[end-4] != cqa || mem.writes[end-3] != cqa+63 || mem.writes[end-2] != eqa || mem.writes[end-1] != eqa+63 {
			t.Fatal("CQ/EQ publication order")
		}
		if binary.BigEndian.Uint32(mem.data[eqa+56:]) != 1 || mem.data[eqa+63] != byte((before>>2)&1) || binary.BigEndian.Uint32(mem.data[cqa+36:]) != 0xfedcba98 {
			t.Fatal("CQ/EQ scratch alias or event mismatch")
		}
	})
	if n != 0 {
		t.Fatalf("receive + notified completion: %g allocations", n)
	}
}
