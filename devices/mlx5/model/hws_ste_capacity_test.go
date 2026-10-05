// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestHWSSteLargeMatcherQueueAndBounds(t *testing.T) {
	m, mem, link, uid, uar, sq, old, target, root, group := userEntryFixture(t)
	in := hwsRequest(uid, hwsSTE, 0, 144)
	in[12], in[33] = 14, 0xb
	// Fill earlier aligned ranges so the RTC uses IDs beyond the old namespace.
	otherOwner := steeringUID(t, m)
	binary.BigEndian.PutUint16(in[2:], otherOwner)
	for range 3 {
		mustCommand(t, m, 0xa00, in)
	}
	// Fixture STE slots consume budget; release them after detaching its RTC.
	oldSTE := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, old}].context[36:40])
	oldContext := m.hwsLeaves[resourceKey{hwsRTC, old}].context
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, 0))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, old, 16))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsSTE, oldSTE, 16))
	binary.BigEndian.PutUint16(in[2:], uid)
	ste := mustCommand(t, m, 0xa00, in)
	if ste != 65536 {
		t.Fatalf("high STE base=%d", ste)
	}
	rtcIn := hwsRequest(uid, hwsRTC, 0, 144)
	copy(rtcIn[16:], oldContext[:])
	binary.BigEndian.PutUint32(rtcIn[52:], ste)
	rtcIn[38], rtcIn[39] = 2, 12 // actual vendor row12 + column2 = 16384 STEs.
	rtc := mustCommand(t, m, 0xa00, rtcIn)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, ethernetFrame()))
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], ethernetFrame()) {
		t.Fatal("large hash matcher did not forward")
	}
	for _, fields := range [][2]byte{{3, 12}, {8, 6}, {0, 15}} {
		bad := bytes.Clone(rtcIn)
		bad[38], bad[39] = fields[0], fields[1]
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	other := steeringUID(t, m)
	bad := bytes.Clone(rtcIn)
	binary.BigEndian.PutUint16(bad[2:], other)
	ownerStatus(t, m, 0xa00, bad, 16, 3)
	assertDestroyReference(t, m, 0xa03, hwsRequest(uid, hwsSTE, ste, 16))
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, true, ethernetFrame()))
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, 0))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, rtc, 16))
	// A small hash RTC at the very end of the large allocation exercises
	// nonzero/high STE offsets without allocating thousands of packet rules.
	rtcIn[38], rtcIn[39] = 0, 0
	binary.BigEndian.PutUint32(rtcIn[56:], 16383)
	rtc = mustCommand(t, m, 0xa00, rtcIn)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, false, ethernetFrame()))
	if m.hwsLeaves[resourceKey{hwsSTE, ste}].slots[16383] == nil {
		t.Fatal("high slot not programmed")
	}
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 2 {
		t.Fatal("high-slot packet missed")
	}
	binary.BigEndian.PutUint32(rtcIn[56:], 16384)
	ownerStatus(t, m, 0xa00, rtcIn, 16, 3)
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 6, true, ethernetFrame()))
	if len(m.hwsLeaves[resourceKey{hwsSTE, ste}].slots) != 0 {
		t.Fatal("delete leaked slot")
	}
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, 0))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, rtc, 16))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsSTE, ste, 16))
}

// First live boot allocated 31754 slots before this 1024-slot request.
func TestHWSSteVendorAggregateSequence(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	total := 0
	for _, x := range [][2]byte{{14, 0xa}, {0, 0xb}, {11, 0xa}, {0, 0xb}, {10, 0xa}, {0, 0xb}, {0, 0xa}, {0, 0xb}, {2, 0xc}, {13, 0xa}, {0, 0xb}, {12, 0xc}, {10, 0xa}} {
		in := hwsRequest(uid, hwsSTE, 0, 144)
		in[12], in[33] = x[0], x[1]
		id := mustCommand(t, m, 0xa00, in)
		if id%(1<<x[0]) != 0 {
			t.Fatal("unaligned range")
		}
		total += 1 << x[0]
	}
	if total != 32778 || len(m.hwsLeaves) != total {
		t.Fatal("captured occupied-slot count changed")
	}
}

func TestHWSSteRow14Depth2QueuedBounds(t *testing.T) {
	m, mem, link, uid, uar, sq, old, target, root, group := userEntryFixture(t)
	in := hwsRequest(uid, hwsSTE, 0, 144)
	in[12], in[33] = 16, 0xb
	// Fill earlier aligned ranges so the RTC uses IDs beyond the old namespace.
	otherOwner := steeringUID(t, m)
	binary.BigEndian.PutUint16(in[2:], otherOwner)
	for range 3 {
		mustCommand(t, m, 0xa00, in)
	}
	// Fixture STE slots consume budget; release them after detaching its RTC.
	oldSTE := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, old}].context[36:40])
	oldContext := m.hwsLeaves[resourceKey{hwsRTC, old}].context
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, 0))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, old, 16))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsSTE, oldSTE, 16))
	binary.BigEndian.PutUint16(in[2:], uid)
	ste := mustCommand(t, m, 0xa00, in)
	if ste != 262144 {
		t.Fatalf("high STE base=%d", ste)
	}
	rtcIn := hwsRequest(uid, hwsRTC, 0, 144)
	copy(rtcIn[16:], oldContext[:])
	binary.BigEndian.PutUint32(rtcIn[52:], ste)
	rtcIn[38], rtcIn[39] = 2, 14 // actual vendor row14 + column2 = 65536 STEs.
	rtc := mustCommand(t, m, 0xa00, rtcIn)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, ethernetFrame()))
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], ethernetFrame()) {
		t.Fatal("large hash matcher did not forward")
	}
	for _, fields := range [][2]byte{{3, 14}, {8, 8}, {0, 17}} {
		bad := bytes.Clone(rtcIn)
		bad[38], bad[39] = fields[0], fields[1]
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	other := steeringUID(t, m)
	bad := bytes.Clone(rtcIn)
	binary.BigEndian.PutUint16(bad[2:], other)
	ownerStatus(t, m, 0xa00, bad, 16, 3)
	assertDestroyReference(t, m, 0xa03, hwsRequest(uid, hwsSTE, ste, 16))
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, true, ethernetFrame()))
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, 0))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, rtc, 16))
	// A small hash RTC at the very end of the large allocation exercises
	// nonzero/high STE offsets without allocating thousands of packet rules.
	rtcIn[38], rtcIn[39] = 0, 0
	binary.BigEndian.PutUint32(rtcIn[56:], 65535)
	rtc = mustCommand(t, m, 0xa00, rtcIn)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, false, ethernetFrame()))
	if m.hwsLeaves[resourceKey{hwsSTE, ste}].slots[65535] == nil {
		t.Fatal("high slot not programmed")
	}
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 2 {
		t.Fatal("high-slot packet missed")
	}
	binary.BigEndian.PutUint32(rtcIn[56:], 65536)
	ownerStatus(t, m, 0xa00, rtcIn, 16, 3)
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 6, true, ethernetFrame()))
	if len(m.hwsLeaves[resourceKey{hwsSTE, ste}].slots) != 0 {
		t.Fatal("delete leaked slot")
	}
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, 0))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, rtc, 16))
	// The full64K direct-index path must not truncate its last index to16bits.
	def := hwsRequest(uid, hwsDefiner, 0, 144)
	def[35] = 61
	binary.BigEndian.PutUint32(def[132:], 0xffffffff)
	did := mustCommand(t, m, 0xa00, def)
	rtcIn[32], rtcIn[37], rtcIn[38], rtcIn[39] = 0x40, 1, 0, 16
	binary.BigEndian.PutUint32(rtcIn[44:], did)
	binary.BigEndian.PutUint32(rtcIn[56:], 0)
	rtc = mustCommand(t, m, 0xa00, rtcIn)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
	frame := ethernetFrame()
	found := false
	for v := 0; v < 65536; v++ {
		binary.BigEndian.PutUint16(frame[2:], uint16(v))
		var tag [44]byte
		copy(tag[20:24], frame[:4])
		if hwsTagHash(tag)&65535 == 65535 {
			found = true
			break
		}
	}
	if !found {
		t.Fatal("no high-row packet fixture")
	}
	binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
	userPostGTA(t, m, mem, uar, sq, offsetWQE(sq, rtc, 8, 65535, false))
	if m.hwsLeaves[resourceKey{hwsRTC, rtc}].indexed[65535] == nil {
		t.Fatal("high direct index missing")
	}
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 3 || !bytes.Equal(link.tx[2], frame) {
		t.Fatal("high direct index packet missed")
	}
	binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
	cq := m.cqs[1].producer
	userPostGTA(t, m, mem, uar, sq, offsetWQE(sq, rtc, 10, 65536, false))
	if mem.data[0x40000+int(cq&3)*64+63] != 0xd0|byte((cq>>2)&1) || len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].indexed) != 1 {
		t.Fatalf("one-past direct index CQbyte=%02x producer=%d entries=%d", mem.data[0x40000+int(cq&3)*64+63], cq, len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].indexed))
	}
	resetGTAQueue(t, m, sq)
	binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
	userPostGTA(t, m, mem, uar, sq, offsetWQE(sq, rtc, 0, 65535, true))
	if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].indexed) != 0 {
		t.Fatal("high direct deletion failed")
	}
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 3 {
		t.Fatal("deleted high direct entry still forwarded")
	}
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, 0))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsRTC, rtc, 16))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsSTE, ste, 16))
}

func TestHWSSteMeasuredAndNextMatcherBudget(t *testing.T) {
	m, _ := sfManager(t)
	uid, other := steeringUID(t, m), steeringUID(t, m)
	total := 0
	for _, x := range [][2]byte{{14, 0xa}, {0, 0xb}, {11, 0xa}, {0, 0xb}, {10, 0xa}, {0, 0xb}, {0, 0xa}, {0, 0xb}, {2, 0xc}, {13, 0xa}, {0, 0xb}, {12, 0xc}, {10, 0xa}, {0, 0xb}, {0, 0xa}, {0, 0xb}, {2, 0xc}, {14, 0xc}, {0, 0xc}} {
		in := hwsRequest(uid, hwsSTE, 0, 144)
		in[12], in[33] = x[0], x[1]
		mustCommand(t, m, 0xa00, in)
		total += 1 << x[0]
	}
	if total != 49170 {
		t.Fatal("measured allocation sequence changed")
	}
	in := hwsRequest(other, hwsSTE, 0, 144)
	in[12], in[33] = 16, 0xa
	main := mustCommand(t, m, 0xa00, in)
	in[12] = 13
	mustCommand(t, m, 0xa00, in) // vendor-derived next collision allocation
	if len(m.hwsLeaves) != 122898 {
		t.Fatal("next matcher occupancy wrong")
	}
	// Fill with64K ranges within the unchanged per-allocation bound.
	in[12] = 16
	for range (hwsSTELimit - 122898) / 65536 {
		mustCommand(t, m, 0xa00, in)
	}
	in[12] = 13
	ownerStatus(t, m, 0xa00, in, 16, 0xf) // only8174slots remain, less than8192
	for log := byte(12); log > 0; log-- {
		if 8174&(1<<log) != 0 {
			in[12] = log
			mustCommand(t, m, 0xa00, in)
		}
	}
	if len(m.hwsLeaves) != hwsSTELimit {
		t.Fatal("shared budget wrong")
	}
	in[12] = 0
	ownerStatus(t, m, 0xa00, in, 16, 0xf)
	binary.BigEndian.PutUint16(in[2:], uid)
	ownerStatus(t, m, 0xa00, in, 16, 0xf)
	ownerStatus(t, m, 0xa03, hwsRequest(uid, hwsSTE, main, 16), 16, 3)
	mustCommand(t, m, 0xa03, hwsRequest(other, hwsSTE, main, 16))
	in[12] = 16
	if got := mustCommand(t, m, 0xa00, in); got != main {
		t.Fatal("large freed range not reused")
	}
	in[12] = 17
	ownerStatus(t, m, 0xa00, in, 16, 3)
}

// Captured native OVS-DOCA inventory after enabling indexed action tables:
// 254305 live slots, no retired allocations, then another 16384-slot matcher.
func TestHWSSteVendorActionTableFootprint(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	total := 0
	for _, allocation := range []struct {
		log, direction byte
		count          int
	}{
		{0, 0xc, 48}, {0, 0xb, 10}, {14, 0xc, 9}, {2, 0xc, 5},
		{0, 0xa, 3}, {10, 0xa, 2}, {13, 0xa, 2}, {14, 0xa, 1},
		{11, 0xa, 1}, {8, 0xc, 1}, {12, 0xc, 1}, {16, 0xa, 1}, {4, 0xc, 1},
	} {
		for range allocation.count {
			in := hwsRequest(uid, hwsSTE, 0, 144)
			in[12], in[33] = allocation.log, allocation.direction
			mustCommand(t, m, 0xa00, in)
			total += 1 << allocation.log
		}
	}
	if total != 254305 {
		t.Fatalf("captured footprint=%d", total)
	}
	in := hwsRequest(uid, hwsSTE, 0, 144)
	in[12], in[33] = 14, 0xc
	mustCommand(t, m, 0xa00, in)
	if len(m.hwsLeaves) != total+16384 {
		t.Fatal("allocation did not reserve the complete range")
	}
}
