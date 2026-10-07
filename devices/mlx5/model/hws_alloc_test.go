// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestHWSMirroredPoolsRespectCapacity(t *testing.T) {
	for _, kind := range []uint16{hwsSTE, hwsSTC} {
		m, _ := sfManager(t)
		uid, other := steeringUID(t, m), steeringUID(t, m)
		in := hwsRequest(uid, kind, 0, 144)
		log := byte(7)
		if kind == hwsSTE {
			log = 14 // Preserve four-domain 16K pool coverage.
		}
		count := uint32(1) << log
		in[12], in[33] = log, 0xa
		original := mustCommand(t, m, 0xa00, in)
		in[33] = 0xb
		mirror := mustCommand(t, m, 0xa00, in)
		if original%count != 0 || mirror%count != 0 || original == mirror {
			t.Fatal("misaligned or overlapping mirror")
		}
		for _, base := range []uint32{original, mirror} {
			q := hwsRequest(uid, kind, base, 16)
			binary.BigEndian.PutUint32(q[12:], count-1)
			out := ownerStatus(t, m, 0xa02, q, 144, 0)
			want := byte(0xa)
			if base == mirror {
				want = 0xb
			}
			if out[33] != want {
				t.Fatal("mirror direction aliased")
			}
			binary.BigEndian.PutUint32(q[12:], count)
			ownerStatus(t, m, 0xa02, q, 144, 3)
			ownerStatus(t, m, 0xa03, hwsRequest(other, kind, base, 16), 16, 3)
			ownerStatus(t, m, 0xa03, hwsRequest(uid, kind, base+1, 16), 16, 3)
		}
		if kind == hwsSTE {
			// Aligned 16K ranges share the budget, including other owners.
			binary.BigEndian.PutUint16(in[2:], other)
			in[33] = 0
			mustCommand(t, m, 0xa00, in)
			in[33] = 0xc
			mustCommand(t, m, 0xa00, in)
			for range hwsSTELimit/16384 - 4 {
				mustCommand(t, m, 0xa00, in)
			}
			binary.BigEndian.PutUint16(in[2:], uid)
		}
		if kind == hwsSTC {
			in[33] = 0
			mustCommand(t, m, 0xa00, in)
			in[33] = 0xc
			mustCommand(t, m, 0xa00, in)
			for range hwsSTCLimit/128 - 4 {
				mustCommand(t, m, 0xa00, in)
			}
		}
		in[12] = 0
		ownerStatus(t, m, 0xa00, in, 16, 0xf)
		binary.BigEndian.PutUint16(in[2:], other)
		ownerStatus(t, m, 0xa00, in, 16, 0xf) // Aggregate capacity, not per UID.
		mustCommand(t, m, 0xa03, hwsRequest(uid, kind, original, 16))
		in[12] = log
		reused := mustCommand(t, m, 0xa00, in)
		if reused != original {
			t.Fatal("freed range was not reused")
		}
		ownerStatus(t, m, 0xa02, hwsRequest(uid, kind, reused, 16), 144, 3)
		ownerStatus(t, m, 0xa02, hwsRequest(uid, kind, 0xffffffff, 16), 144, 5)
		ownerStatus(t, m, 0xa02, hwsRequest(uid, kind, 0, 16), 144, 5)
	}
}

func TestHWSMirrorHighIDsQueueAndReferences(t *testing.T) {
	m, mem, link, uid, uar, sqn, old, target, root, group := userEntryFixture(t)
	rtcIn := hwsRequest(uid, hwsRTC, 0, 144)
	copy(rtcIn[16:], m.hwsLeaves[resourceKey{hwsRTC, old}].context[:])
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, 0))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, old, 16))
	// Replace fixture's small allocations with the actual original+mirror pools.
	var small []resourceKey
	for key, leaf := range m.hwsLeaves {
		if (key.kind == hwsSTE || key.kind == hwsSTC) && key.id%leaf.count == 0 {
			small = append(small, key)
		}
	}
	for _, key := range small {
		mustCommand(t, m, 0xa03, hwsRequest(uid, key.kind, key.id, 16))
	}
	ids := make(map[uint16]uint32)
	for _, kind := range []uint16{hwsSTE, hwsSTC} {
		in := hwsRequest(uid, kind, 0, 144)
		if kind == hwsSTC {
			in[12], in[33] = 7, 0
			mustCommand(t, m, 0xa00, in)
			in[33] = 0xc
			mustCommand(t, m, 0xa00, in)
		}
		in[12], in[33] = 7, 0xa
		mustCommand(t, m, 0xa00, in)
		in[33] = 0xb
		ids[kind] = mustCommand(t, m, 0xa00, in)
		want := uint32(256)
		if kind == hwsSTC {
			want = 512
		}
		if ids[kind] != want {
			t.Fatal("test did not reach mirrored ID range")
		}
	}
	for i, pos := range []byte{0, 3, 5, 6, 7} {
		action := byte(0)
		if i == 1 {
			action = 0x86
		}
		mustCommand(t, m, 0xa01, stcModify(uid, ids[hwsSTC], uint32(123+i), action, pos, 0))
	}
	binary.BigEndian.PutUint32(rtcIn[48:], ids[hwsSTC])
	binary.BigEndian.PutUint32(rtcIn[52:], ids[hwsSTE])
	binary.BigEndian.PutUint32(rtcIn[56:], 124)
	for _, offset := range []uint32{125, 128, 0xfffffffc} {
		bad := append([]byte(nil), rtcIn...)
		binary.BigEndian.PutUint32(bad[56:], offset)
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	rtc := mustCommand(t, m, 0xa00, rtcIn)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
	for kind, id := range ids {
		assertDestroyReference(t, m, 0xa03, hwsRequest(uid, kind, id, 16))
	}
	w := gtaWQE(sqn, rtc, 0, false, ethernetFrame())
	for i := 0; i < 5; i++ {
		offset := uint32(123 + i)
		if i == 0 {
			offset |= 4 << 29
		}
		binary.BigEndian.PutUint32(w[20+i*4:], offset)
	}
	userPostGTA(t, m, mem, uar, sqn, w)
	if mem.data[0x4003f] != 0 {
		t.Fatal("high-ID activation failed")
	}
	if m.hwsLeaves[resourceKey{hwsSTE, ids[hwsSTE]}].slots[124] == nil {
		t.Fatal("STE offset was confused with object ID")
	}
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], ethernetFrame()) {
		t.Fatal("mirrored high-ID rule did not forward unchanged bytes")
	}
	ownerStatus(t, m, 0xa01, stcModify(uid, ids[hwsSTC], 127, 0, 7, 0), 16, 6)
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 2, true, ethernetFrame()))
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("deleted high-ID rule continued forwarding")
	}
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, 0))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, rtc, 16))
	for kind, id := range ids {
		mustCommand(t, m, 0xa03, hwsRequest(uid, kind, id, 16))
		ownerStatus(t, m, 0xa02, hwsRequest(uid, kind, id, 16), 144, 5)
		in := hwsRequest(uid, kind, 0, 144)
		in[12], in[33] = 7, 0xb
		if mustCommand(t, m, 0xa00, in) != id {
			t.Fatal("high range did not recycle")
		}
	}
}

func TestHWSFragmentedSlotsDoNotInflateCapacity(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := hwsRequest(uid, hwsSTE, 0, 144)
	in[33] = 0xa
	ids := make([]uint32, 256)
	for i := range ids {
		ids[i] = mustCommand(t, m, 0xa00, in)
	}
	// Fill the rest with bounded ranges before fragmenting the singles.
	// Fill bulk capacity in descending powers of two. The 256 single-slot
	// fragmentation exercise stays unchanged without quadratic 128-slot fills.
	remaining := hwsSTELimit - 256
	for remaining >= 1<<16 {
		in[12] = 16
		mustCommand(t, m, 0xa00, in)
		remaining -= 1 << 16
	}
	for log := byte(15); log > 0; log-- {
		if remaining&(1<<log) != 0 {
			in[12] = log
			mustCommand(t, m, 0xa00, in)
		}
	}
	for i, id := range ids {
		if i%2 == 1 {
			mustCommand(t, m, 0xa03, hwsRequest(uid, hwsSTE, id, 16))
		}
	}
	in[12] = 7
	base := mustCommand(t, m, 0xa00, in)
	if base < 256 {
		t.Fatal("large allocation overlapped fragmented single slots")
	}
	ownerStatus(t, m, 0xa00, in, 16, 0xf)
	if len(m.hwsLeaves) != hwsSTELimit {
		t.Fatal("sparse IDs increased resource capacity")
	}
	for i, id := range ids {
		if i%2 == 0 {
			ownerStatus(t, m, 0xa02, hwsRequest(uid, hwsSTE, id, 16), 144, 0)
		}
	}
}
