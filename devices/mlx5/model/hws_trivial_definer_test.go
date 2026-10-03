// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestHWSTrivialDefinerQueuedWildcardAndDelete(t *testing.T) {
	m, mem, link, uid, uar, sq, old, target, root, group := userEntryFixture(t)
	in := hwsRequest(uid, hwsRTC, 0, 144)
	copy(in[16:], m.hwsLeaves[resourceKey{hwsRTC, old}].context[:])
	// The vendor opposite-direction RTC uses its queried trivial definer with
	// row/depth0, format8DW and ALWAYS, rather than an allocated user definer.
	in[32] |= 0x10
	in[38], in[39] = 0, 0
	clear(in[44:48])
	rtc := mustCommand(t, m, 0xa00, in)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	send := func(frame []byte, want int) {
		t.Helper()
		if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
			t.Fatal(err)
		}
		if len(link.tx) != want {
			t.Fatalf("got%d frames want%d", len(link.tx), want)
		}
	}
	send(ethernetFrame(), 0)
	w := gtaWQE(sq, rtc, 0, false, ethernetFrame())
	for i := 96; i < 128; i++ {
		w[i] = 0xa5
	}
	userPostGTA(t, m, mem, uar, sq, w)
	send(ethernetFrame(), 1)
	another := bytes.Clone(ethernetFrame())
	another[5] ^= 0xff
	another[12], another[13] = 0x86, 0xdd
	send(another, 2)
	if !bytes.Equal(link.tx[1], another) {
		t.Fatal("wildcard modified bytes")
	}
	// Removal ignores tag just as insertion does; ID0 is not a packet shortcut.
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, true, another))
	send(ethernetFrame(), 2)
	for _, op := range []uint16{0xa01, 0xa02, 0xa03} {
		ownerStatus(t, m, op, hwsRequest(uid, hwsDefiner, 0, 16), 144, 5)
	}
	if m.hwsLeaves[resourceKey{hwsDefiner, 0}] != nil {
		t.Fatal("firmware definer became mutable resource")
	}
	for _, at := range []int{32, 48, 52} {
		bad := bytes.Clone(in)
		binary.BigEndian.PutUint32(bad[at:], 0)
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	// Nonzero references remain owned; zero is the sole documented builtin.
	other := steeringUID(t, m)
	foreign := hwsRequest(other, hwsDefiner, 0, 144)
	foreign[35] = 61
	fid := mustCommand(t, m, 0xa00, foreign)
	for _, id := range []uint32{fid, 0xffffff} {
		bad := bytes.Clone(in)
		binary.BigEndian.PutUint32(bad[44:], id)
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	mustCommand(t, m, 0xa03, hwsRequest(other, hwsDefiner, fid, 16))
	binary.BigEndian.PutUint32(in[44:], fid)
	ownerStatus(t, m, 0xa00, in, 16, 3)
	m.resetResources()
	if len(m.hwsLeaves) != 0 {
		t.Fatal("reset leaked resources")
	}
}
func TestHWSTrivialDefinerCapabilityIdentity(t *testing.T) {
	m, _ := sfManager(t)
	for _, mode := range []uint16{0, 1} {
		q := make([]byte, 16)
		binary.BigEndian.PutUint16(q[6:], 0x36|mode)
		out := firmware(t, m, 0x100, q, 4112)
		if out[0] != 0 || binary.BigEndian.Uint32(out[52:56]) != 0 {
			t.Fatal("trivial definer changed from advertised zero")
		}
	}
}
