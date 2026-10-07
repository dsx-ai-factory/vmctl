// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestHWSRTCMissCapturedEnabledEndTable(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	base := rtcRequest(t, m, uid, 0xa)
	ste := hwsRequest(uid, hwsSTE, 0, 144)
	ste[12], ste[33] = 14, 0xa
	sid := mustCommand(t, m, 0xa00, ste)
	end := graphTable(t, m, uid, 254, true)
	in, err := hex.DecodeString("0a00000200000041000000000000000000000000000000000000000000000000100000030000020c040a000000000001000001000000400000000000000000e40000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint16(in[2:], uid)
	copy(in[32:36], base[32:36])
	in[32] |= 0x10
	copy(in[44:52], base[44:52])
	binary.BigEndian.PutUint32(in[52:], sid)
	binary.BigEndian.PutUint32(in[60:], end)
	rtc := mustCommand(t, m, 0xa00, in)
	del := steeringRequest(uid, 64)
	del[16] = 4
	binary.BigEndian.PutUint32(del[20:], end)
	assertDestroyReference(t, m, 0x931, del)
	for _, foreign := range []uint32{graphTable(t, m, steeringUID(t, m), 254, true), 0xffffff} {
		bad := bytes.Clone(in)
		binary.BigEndian.PutUint32(bad[60:], foreign)
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, rtc, 16))
	mustCommand(t, m, 0x931, del)
	ownerStatus(t, m, 0xa00, in, 16, 3)
}

func TestHWSRTCMissQueuedProgressionAndCycleAtomicity(t *testing.T) {
	m, mem, link, uid, uar, sq, old, target, root, group := userEntryFixture(t)
	end := graphTable(t, m, uid, 254, true)
	terminal := graphTable(t, m, uid, 255, false)
	g := steeringRequest(uid, 1024)
	g[16] = 4
	binary.BigEndian.PutUint32(g[20:], terminal)
	gid := mustCommand(t, m, 0x933, g)
	f := steeringRequest(uid, 840)
	f[16] = 4
	binary.BigEndian.PutUint32(f[20:], terminal)
	set(f[64:], "flow_context", "group_id", uint64(gid))
	set(f[64:], "flow_context", "action", 4)
	set(f[64:], "flow_context", "destination_list_size", 1)
	binary.BigEndian.PutUint32(f[832:], 0xffff)
	mustCommand(t, m, 0x936, f)
	mustCommand(t, m, 0x93c, missModify(uid, end, 1, terminal, 0, 0))
	ri := hwsRequest(uid, hwsRTC, 0, 144)
	copy(ri[16:], m.hwsLeaves[resourceKey{hwsRTC, old}].context[:])
	binary.BigEndian.PutUint32(ri[60:], end)
	rtc := mustCommand(t, m, 0xa00, ri)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	send := func(want int) {
		t.Helper()
		if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
			t.Fatal(err)
		}
		if len(link.tx) != want {
			t.Fatalf("forward count%d want%d", len(link.tx), want)
		}
	}
	send(1) // Empty RTC->unbound RTC end table->ordinary terminal miss.
	stc := binary.BigEndian.Uint32(ri[48:])
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 5, 0x83, 3, 0))
	w := gtaWQE(sq, rtc, 0, false, ethernetFrame())
	binary.BigEndian.PutUint32(w[24:], 5)
	userPostGTA(t, m, mem, uar, sq, w)
	send(1)
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, true, ethernetFrame()))
	send(2)
	// Binding the same RTC to its own miss target would recurse forever.
	ownerStatus(t, m, 0x93c, rtcBind(uid, end, 0, rtc), 16, 3)
	if m.tables[end].rtcs != [2]uint32{} {
		t.Fatal("failed cycle bind published")
	}
	send(3)
	// Same-level end FT chaining is normal: next matcher is attached here.
	next := graphTable(t, m, uid, 254, true)
	ri2 := bytes.Clone(ri)
	binary.BigEndian.PutUint32(ri2[60:], next)
	nextRTC := mustCommand(t, m, 0xa00, ri2)
	mustCommand(t, m, 0x93c, rtcBind(uid, end, 0, nextRTC))
	mustCommand(t, m, 0x93c, missModify(uid, next, 1, terminal, 0, 0))
	send(4)
	ownerStatus(t, m, 0x93c, rtcBind(uid, next, 0, rtc), 16, 3)
	if m.tables[next].rtcs != [2]uint32{} {
		t.Fatal("indirect cycle published")
	}
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, nextRTC, 4, false, ethernetFrame()))
	send(5)
	if !bytes.Equal(link.tx[4], ethernetFrame()) {
		t.Fatal("miss chain edited bytes")
	}
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, nextRTC, 6, true, ethernetFrame()))
	mustCommand(t, m, 0x93c, rtcBind(uid, end, 0, 0))
	send(6)
	// A disconnected entry with no configured fallback is a real miss.
	mustCommand(t, m, 0x93c, missModify(uid, end, 1, 0, 0, 0))
	send(6)
}

func TestHWSRTCMissSelectorCycleIsAtomic(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	low := graphTable(t, m, uid, 1, true)
	high := graphTable(t, m, uid, 2, true)
	ri := rtcRequest(t, m, uid, 0xb)
	binary.BigEndian.PutUint32(ri[60:], low)
	rtc := mustCommand(t, m, 0xa00, ri)
	mustCommand(t, m, 0x93c, rtcBind(uid, high, 0, rtc))
	// Level ordering alone allows low->high, but high's RTC misses back to low.
	ownerStatus(t, m, 0x93c, missModify(uid, low, 1, high, 0, 0), 16, 3)
	if get(m.tables[low].context, "flow_table_context", "table_miss_action") != 0 {
		t.Fatal("failed selector cycle changed miss action")
	}
	// A dangling nonzero reference is not the valid unbound case. Only this
	// corrupted-state test bypasses lifecycle commands to verify fail-closed.
	m.tables[low].rtcs[1] = 0xdead
	match := packetMatch(ethernetFrame())
	set(match[64:], "fte_match_set_misc", "source_port", 0)
	if _, _, end, lookupErr := m.walkFlowResult(low, match, nil); lookupErr == nil || end != flowInvalid {
		t.Logf("lookup diagnostic: %v", lookupErr)
		t.Fatal("dangling RTC followed default")
	}
}
