// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestHWSSTC1024QueuedLastSlot(t *testing.T) {
	m, mem, link, uid, uar, sq, old, target, root, group := userEntryFixture(t)
	ri := hwsRequest(uid, hwsRTC, 0, 144)
	copy(ri[16:], m.hwsLeaves[resourceKey{hwsRTC, old}].context[:])
	in := hwsRequest(uid, hwsSTC, 0, 144)
	in[12] = 10
	in[33] = ri[41]
	stc := mustCommand(t, m, 0xa00, in)
	for i, pos := range []byte{0, 3, 5, 6, 7} {
		action := byte(0)
		if i == 1 {
			action = 0x86
		}
		mustCommand(t, m, 0xa01, stcModify(uid, stc, uint32(1019+i), action, pos, 0))
	}
	ownerStatus(t, m, 0xa01, stcModify(uid, stc, 1024, 0, 7, 0), 16, 3)
	binary.BigEndian.PutUint32(ri[48:], stc)
	rtc := mustCommand(t, m, 0xa00, ri)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	w := gtaWQE(sq, rtc, 0, false, ethernetFrame())
	for i := 0; i < 5; i++ {
		v := uint32(1019 + i)
		if i == 0 {
			v |= 4 << 29
		}
		binary.BigEndian.PutUint32(w[20+4*i:], v)
	}
	userPostGTA(t, m, mem, uar, sq, w)
	if mem.data[0x4003f]>>4 == 0xd {
		t.Fatal("high STC queued rule rejected")
	}
	if _, e := m.forwardSwitch(switchPacket{frame: ethernetFrame()}); e != nil {
		t.Fatal(e)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], ethernetFrame()) {
		t.Fatal("high-slot rule did not forward")
	}
	ownerStatus(t, m, 0xa01, stcModify(uid, stc, 1023, 0, 7, 0), 16, 6)
	assertDestroyReference(t, m, 0xa03, hwsRequest(uid, hwsSTC, stc, 16))
	bad := bytes.Clone(w)
	binary.BigEndian.PutUint16(bad[1:], 2)
	binary.BigEndian.PutUint32(bad[36:], 1024)
	userPostGTA(t, m, mem, uar, sq, bad)
	if mem.data[0x4007f]>>4 != 0xd {
		t.Fatal("one-past high STC offset accepted")
	}
	resetGTAQueue(t, m, sq)
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, true, ethernetFrame()))
	if mem.data[0x400bf]>>4 == 0xd {
		t.Fatal("high-slot deletion rejected")
	}
	if _, e := m.forwardSwitch(switchPacket{frame: ethernetFrame()}); e != nil {
		t.Fatal(e)
	}
	if len(link.tx) != 1 {
		t.Fatal("deleted high-slot rule forwarded")
	}
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, 0))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, rtc, 16))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsSTC, stc, 16))
	if got := mustCommand(t, m, 0xa00, in); got != stc {
		t.Fatal("1024-slot range not reused")
	}
}
func TestHWSSTC8192SharedBudget(t *testing.T) {
	m, _ := sfManager(t)
	a, b := steeringUID(t, m), steeringUID(t, m)
	ids := make([]uint32, 8)
	domains := []byte{0, 1, 0xa, 0xb, 0xc}
	for i := range ids {
		uid := a
		if i%2 != 0 {
			uid = b
		}
		in := hwsRequest(uid, hwsSTC, 0, 144)
		in[12] = 10
		in[33] = domains[i%len(domains)]
		ids[i] = mustCommand(t, m, 0xa00, in)
		if ids[i]%1024 != 0 {
			t.Fatal("unaligned STC allocation")
		}
	}
	for _, uid := range []uint16{a, b} {
		in := hwsRequest(uid, hwsSTC, 0, 144)
		ownerStatus(t, m, 0xa00, in, 16, 0xf)
		in[12] = 11
		ownerStatus(t, m, 0xa00, in, 16, 3)
	}
	ownerStatus(t, m, 0xa03, hwsRequest(a, hwsSTC, ids[1], 16), 16, 3)
	mustCommand(t, m, 0xa03, hwsRequest(b, hwsSTC, ids[1], 16))
	in := hwsRequest(a, hwsSTC, 0, 144)
	in[12] = 10
	if got := mustCommand(t, m, 0xa00, in); got != ids[1] {
		t.Fatal("shared budget failed reuse")
	}
	ownerStatus(t, m, 0xa02, hwsRequest(b, hwsSTC, ids[1], 16), 144, 3)
}
func TestHWSSTCLargeCapabilityContract(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for _, owner := range []uint16{0, uid} {
		for _, mode := range []uint16{0, 1} {
			in := steeringRequest(owner, 16)
			binary.BigEndian.PutUint16(in[6:], 0x36|mode)
			out := ownerStatus(t, m, 0x100, in, 4112, 0)
			if out[17] != 13 || out[21] != 10 {
				t.Fatalf("STC logs aggregate%d allocation%d", out[17], out[21])
			}
		}
	}
}
