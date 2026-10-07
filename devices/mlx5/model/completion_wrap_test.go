// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

func TestCompletionConsumer16BitRollover(t *testing.T) {
	m, mem, _ := packetFixture(t)
	for n := uint32(0); n < 65540; n++ {
		available, err := m.cqAvailable(1)
		if err != nil {
			t.Fatal(err)
		}
		if !available {
			t.Fatalf("drained CQ reported full: completed=%d producer=%d consumer16=%d", n, m.cqs[1].producer, uint16(n))
		}
		if err := m.completePacket(1, [64]byte{}); err != nil {
			t.Fatal(err)
		}
		binary.BigEndian.PutUint32(mem.data[0x30000:], uint32(uint16(n+1)))
	}
}

func TestCompletionConsumerRolloverCapacity(t *testing.T) {
	for _, producer := range []uint32{65536, 65548, 1 << 24, ^uint32(0)} {
		for _, mask := range []uint32{0xffff, 0xffffff} {
			for _, size := range []uint{2, 15} {
				m, mem, _ := packetFixture(t)
				cq := m.cqs[1]
				cq.producer = producer
				cq.ring.logSize = size
				capacity := uint32(1) << size
				for _, pending := range []uint32{0, 1, capacity - 1, capacity} {
					ci := (producer - pending) & mask
					binary.BigEndian.PutUint32(mem.data[0x30000:], ci)
					available, err := m.cqAvailable(1)
					if err != nil {
						t.Fatal(err)
					}
					if available != (pending < capacity) {
						t.Fatalf("producer=%d mask=%x size=%d pending=%d available=%v", producer, mask, size, pending, available)
					}
				}
			}
		}
	}
}

func TestCompletionArmAfterConsumerRollover(t *testing.T) {
	m, _, _ := packetFixture(t)
	cq := m.cqs[1]
	cq.producer = 65548
	var db [8]byte
	binary.BigEndian.PutUint32(db[:], 12)
	binary.BigEndian.PutUint32(db[4:], 1)
	if err := m.armCQ(2, db); err != nil {
		t.Fatal(err)
	}
	if !cq.armed {
		t.Fatal("empty wrapped CQ did not stay armed")
	}
	if err := m.completePacket(1, [64]byte{}); err != nil {
		t.Fatal(err)
	}
	if cq.armed {
		t.Fatal("completion after rollover did not notify")
	}
}
