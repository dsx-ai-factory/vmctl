// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestUMRErrorFlushesRecoveryBarrier(t *testing.T) {
	m, mem, link := packetFixture(t)
	sq := m.objects[resourceKey{0x904, 1}]
	delete(m.objects, resourceKey{0x904, 1})
	m.objects[resourceKey{0x500, 1}] = sq
	sq.registrationOnly = true
	sq.ring.logSize = 3
	// A well-framed UMR with an invalid key gets an error completion.
	post := func(counter uint16) {
		w := mem.data[0x50000+int(counter)*64:][:128]
		w[3] = 0x25
		binary.BigEndian.PutUint16(w[1:], counter)
		binary.BigEndian.PutUint32(w[4:], 1<<8|8)
		binary.BigEndian.PutUint32(w[12:], 0xdead00)
		binary.BigEndian.PutUint32(mem.data[0x30014:], uint32(counter)+2)
		m.ringSQ(2, 1)
		if err := m.HandleEvents(); err != nil {
			t.Fatal(err)
		}
	}
	post(0)
	if mem.data[0x40037] != 2 || sq.consumer != 2 {
		t.Fatalf("failed request not retired: syndrome=%d consumer=%d", mem.data[0x40037], sq.consumer)
	}
	// Driver recovery posts another WQE after the QP has entered error.
	// It must get WR_FLUSH_ERR even with success signaling disabled.
	post(2)
	if mem.data[0x40077] != 5 || sq.consumer != 4 {
		t.Fatalf("recovery barrier not flushed: syndrome=%d consumer=%d", mem.data[0x40077], sq.consumer)
	}
	if len(link.tx) != 0 {
		t.Fatal("registration WQE reached packet transport")
	}
	if len(m.ready) != 0 {
		t.Fatal("empty errored queue keeps scheduling work")
	}
}
