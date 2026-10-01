// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestFragmentedSendUsesBoundedAllocations(t *testing.T) {
	m, mem, _ := packetFixture(t)
	frame := bytes.Repeat([]byte{0x42}, 9054)
	copy(frame, ethernetFrame())
	const inline = 54
	wqe := make([]byte, 144)
	wqe[3] = 0x0a
	binary.BigEndian.PutUint16(wqe[28:], inline)
	copy(wqe[30:], frame[:inline])
	for i := 0; i < 3; i++ {
		ds := wqe[96+i*16:]
		binary.BigEndian.PutUint32(ds, 3000)
		binary.BigEndian.PutUint32(ds[4:], 0x144)
		binary.BigEndian.PutUint64(ds[8:], uint64(0x60000+i*4096))
		copy(mem.data[0x60000+i*4096:], frame[inline+i*3000:inline+(i+1)*3000])
	}
	sq := m.objects[resourceKey{0x904, 1}]
	var got [][]byte
	allocations := testing.AllocsPerRun(50, func() {
		var ok bool
		var err error
		got, ok, err = m.sendFrames(sq, wqe)
		if err != nil || !ok {
			t.Fatalf("send: valid=%v error=%v", ok, err)
		}
	})
	if len(got) != 1 || !bytes.Equal(got[0], frame) {
		t.Fatal("fragmented frame changed")
	}
	// One frame allocation and its returned slice; leave one allocation of
	// headroom while rejecting geometric growth at each fragment boundary.
	if allocations > 3 {
		t.Fatalf("fragmented send allocated %.0f times; want at most 3", allocations)
	}
}
