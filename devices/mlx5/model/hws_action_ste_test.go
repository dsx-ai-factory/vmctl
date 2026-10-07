// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

// Vendor matcher.c STE_ARRAY: BY_OFFSET, no hash definer, trivial definer 0.
// action.c hit_next_action encodes the next STE index shifted left six in DW4.
func actionFixture(t *testing.T) (*Model, *memory, *testLink, uint32, uint32, uint32, uint32) {
	t.Helper()
	m, mem, link, sq, match, table := gtaFixture(t)
	source := m.hwsLeaves[resourceKey{hwsRTC, match}]
	in := hwsRequest(0, hwsRTC, 0, 144)
	copy(in[16:], source.context[:])
	in[32] = 0x50
	in[37] = 0
	clear(in[44:48])
	pool := hwsRequest(0, hwsSTE, 0, 144)
	pool[12] = 2
	pool[33] = 0xb
	ste := mustCommand(t, m, 0xa00, pool)
	binary.BigEndian.PutUint32(in[52:], ste)
	action := mustCommand(t, m, 0xa00, in)
	stc := binary.BigEndian.Uint32(source.context[32:36])
	mustCommand(t, m, 0xa01, stcModify(0, stc, 5, 0x80, 3, ste))
	gtaRoot(t, m, table)
	return m, mem, link, sq, match, action, ste
}
func actionWrite(sq, rtc uint32, seq uint16, index uint32) []byte {
	w := gtaWQE(sq, rtc, seq, false, ethernetFrame())
	binary.BigEndian.PutUint32(w[16:], index)
	clear(w[96:])
	return w
}
func TestHWSActionSTEChain(t *testing.T) {
	m, mem, link, sq, match, action, _ := actionFixture(t)
	postGTA(t, m, mem, sq, actionWrite(sq, action, 0, 2))
	w := gtaWQE(sq, match, 2, false, ethernetFrame())
	binary.BigEndian.PutUint32(w[24:], 5)
	binary.BigEndian.PutUint32(w[80:], 2<<6)
	postGTA(t, m, mem, sq, w)
	if mem.data[0x4007f]>>4 == 0xd {
		t.Fatal("jump programming failed")
	}
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatalf("action chain forwarded %d packets", len(link.tx))
	}
	// Replace the destination entry with DROP; source rule must see it dynamically.
	stc := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, action}].context[32:36])
	mustCommand(t, m, 0xa01, stcModify(0, stc, 6, 0x83, 3, 0))
	w = actionWrite(sq, action, 4, 2)
	binary.BigEndian.PutUint32(w[24:], 6)
	postGTA(t, m, mem, sq, w)
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("cached destination survived action replacement")
	}
	// A self-loop is bounded by the common packet traversal budget.
	w = actionWrite(sq, action, 6, 2)
	binary.BigEndian.PutUint32(w[24:], 5)
	binary.BigEndian.PutUint32(w[80:], 2<<6)
	postGTA(t, m, mem, sq, w)
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("cyclic action chain escaped")
	}
}

func TestHWSActionSTERetirement(t *testing.T) {
	m, mem, link, sq, match, action, ste := actionFixture(t)
	postGTA(t, m, mem, sq, actionWrite(sq, action, 0, 2))
	w := gtaWQE(sq, match, 2, false, ethernetFrame())
	binary.BigEndian.PutUint32(w[24:], 5)
	binary.BigEndian.PutUint32(w[80:], 2<<6)
	postGTA(t, m, mem, sq, w)
	pool := m.hwsLeaves[resourceKey{hwsSTE, ste}]
	life := m.resourceLife[resourceKey{hwsSTE, ste}]
	if life == nil || life.incoming < 2 {
		t.Fatal("RTC and jump STC did not hold STE references")
	}
	// Retiring the allocation invalidates cached execution immediately, but the
	// ID must remain reserved until both RTC and jump STC references detach.
	m.retireHWS(hwsSTE, ste, pool)
	if !m.retiredSlots[resourceKey{hwsSTE, ste}] {
		t.Fatal("retired ID reused while referenced")
	}
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 0 {
		t.Fatal("jump executed a retired pool")
	}
	m.retireHWS(hwsRTC, action, m.hwsLeaves[resourceKey{hwsRTC, action}])
	stcID := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, match}].context[32:36])
	m.retireHWS(hwsSTC, stcID, m.hwsLeaves[resourceKey{hwsSTC, stcID}])
	if m.retiredSlots[resourceKey{hwsSTE, ste}] {
		t.Fatal("retired STE did not reclaim after last reference")
	}
}

func TestHWSActionSTERejectBadJump(t *testing.T) {
	for _, encoded := range []uint32{1, 4 << 6} {
		m, mem, _, sq, match, _, _ := actionFixture(t)
		w := gtaWQE(sq, match, 0, false, ethernetFrame())
		binary.BigEndian.PutUint32(w[24:], 5)
		binary.BigEndian.PutUint32(w[80:], encoded)
		postGTA(t, m, mem, sq, w)
		if mem.data[0x4003f]>>4 != 0xd {
			t.Fatalf("invalid offset %d accepted", encoded)
		}
	}
	m, _, _, _, _, _, ste := actionFixture(t)
	param := make([]byte, 16)
	binary.BigEndian.PutUint32(param, ste)
	if err := m.validateActionSTEJump(1, 0xb, 3, param); err == nil {
		t.Fatal("foreign UID accepted")
	}
	if err := m.validateActionSTEJump(0, 0xa, 3, param); err == nil {
		t.Fatal("wrong direction accepted")
	}
	param[8] = 1
	if err := m.validateActionSTEJump(0, 0xb, 3, param); err == nil {
		t.Fatal("hash jump accepted as indexed jump")
	}
}

func TestHWSCapturedVendorActionRTC(t *testing.T) {
	data, err := os.ReadFile("testdata/rtc/vendor-by-offset-no-definer.hex")
	if err != nil {
		t.Fatal(err)
	}
	request, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil {
		t.Fatal(err)
	}
	m, _ := sfManager(t)
	steeringUID(t, m)
	uid := steeringUID(t, m)
	if uid != binary.BigEndian.Uint16(request[2:4]) {
		t.Fatal("fixture UID changed")
	}
	pd := binary.BigEndian.Uint32(request[32:36]) & 0xffffff
	for i := uint32(0); i < pd; i++ {
		mustCommand(t, m, 0x800, steeringRequest(uid, 16))
	}
	for _, r := range []struct {
		kind uint16
		at   int
	}{{hwsSTC, 48}, {hwsSTE, 52}} {
		target := binary.BigEndian.Uint32(request[r.at : r.at+4])
		for id := uint32(0); id < target; {
			in := hwsRequest(uid, r.kind, 0, 144)
			in[12] = 10
			in[33] = request[41]
			id = mustCommand(t, m, 0xa00, in)
			if id > target {
				t.Fatal("allocation IDs no longer match capture")
			}
		}
	}
	id := mustCommand(t, m, 0xa00, request)
	if m.hwsLeaves[resourceKey{hwsRTC, id}].context[21] != 0 {
		t.Fatal("captured action descriptor changed")
	}
}
