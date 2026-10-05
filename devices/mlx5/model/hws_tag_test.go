// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func tagSTC(t *testing.T, m *Model, uid uint16, stc uint32) {
	t.Helper()
	in, err := hex.DecodeString("0a01000200000040000001000000001e000000000000000100000000000000000000050c000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint16(in[2:], uid)
	binary.BigEndian.PutUint32(in[8:], stc)
	binary.BigEndian.PutUint32(in[12:], 2)
	mustCommand(t, m, 0xa01, in)
}
func tagWQE(sq, rtc uint32, index uint16, value uint32, copyB bool) []byte {
	w := gtaWQE(sq, rtc, index, false, ethernetFrame())
	binary.BigEndian.PutUint32(w[84:], value)
	if copyB {
		binary.BigEndian.PutUint32(w[20:], 3<<29)
		clear(w[36:40])
	}
	return w
}
func postTagReceive(mem *memory, m *Model) {
	rq := m.objects[resourceKey{0x908, 1}]
	i := rq.consumer
	copy(mem.data[0x52000+int(i&3)*16:0x52010+int(i&3)*16], mem.data[0x52000:0x52010])
	binary.BigEndian.PutUint32(mem.data[0x32000:], i+1)
	binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
}
func TestHWSTagQueuedReceiveAndZero(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, stc, target, root, group := ownedNICGraph(t)
	tagSTC(t, m, uid, stc)
	copyB := stcModify(uid, stc, 3, 5, 6, 0)
	copy(copyB[48:], []byte{0x30, 0x52, 0, 0, 0, 0x50, 0, 0})
	mustCommand(t, m, 0xa01, copyB)
	edit := metadataAlloc(0, 0, 0xfedcba98)
	edit[12] = 0
	binary.BigEndian.PutUint16(edit[16:], 0x1052)
	eid := mustCommand(t, m, 0x940, edit)
	jump := nicEntryJump(0, root, group, target)
	set(jump[64:], "flow_context", "action", 0x44)
	set(jump[64:], "flow_context", "modify_header_id", uint64(eid))
	mustCommand(t, m, 0x936, jump)
	userPostGTA(t, m, mem, uar, sq, tagWQE(sq, rtc, 0, 0xabcdef, true))
	ownerStatus(t, m, 0xa01, stcModify(uid, stc, 2, 0, 5, 0), 16, 6)
	frame := ethernetFrame()
	for _, tc := range []struct {
		value uint32
		index uint16
	}{{0xabcdef, 0}, {0, 2}} {
		if tc.index != 0 {
			binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
			userPostGTA(t, m, mem, uar, sq, tagWQE(sq, rtc, tc.index, tc.value, true))
		}
		postTagReceive(mem, m)
		before := m.cqs[1].producer
		// Seed nonzero prior tag to prove explicit TAG0 overwrites it. The
		// installed rule still executes via the real shared packet walker.
		rqn, tag, b, received, match, lookupErr := m.steerPacketTagged(packetMatch(frame), frame, 0, 0x123456)
		if lookupErr != nil {
			t.Fatal(lookupErr)
		}
		if _, err := m.dispatchReceive(m.objects[resourceKey{0x908, rqn}], received, tag, b, match, 0); err != nil {
			t.Fatal(err)
		}
		at := 0x40000 + int(before&3)*64
		if binary.BigEndian.Uint32(mem.data[at+56:]) != tc.value || binary.BigEndian.Uint32(mem.data[at+36:]) != 0xfedcba98 || !bytes.Equal(mem.data[0x64000:0x64036], frame[6:]) {
			t.Fatal("TAG/B/bytes mismatch")
		}
	}
	binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, true, frame))
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 2, 0, 5, 0))
	binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
	userPostGTA(t, m, mem, uar, sq, tagWQE(sq, rtc, 6, 0, true))
	postTagReceive(mem, m)
	before := m.cqs[1].producer
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	at := 0x40000 + int(before&3)*64
	if binary.BigEndian.Uint32(mem.data[at+56:]) != 0 || binary.BigEndian.Uint32(mem.data[at+36:]) != 0xfedcba98 {
		t.Fatal("no-TAG packet leaked old mark or lost B")
	}
}
func TestHWSTagCompletionAndMalformedAtomicity(t *testing.T) {
	t.Run("CQretry", func(t *testing.T) {
		m, mem, _, uid, uar, sq, rtc, stc, target, root, group := ownedNICGraph(t)
		tagSTC(t, m, uid, stc)
		w := tagWQE(sq, rtc, 0, 0x654321, false)
		copy(mem.data[0x50000:], w)
		binary.BigEndian.PutUint32(mem.data[0x31004:], 2)
		mem.failWrite = 0x4003f
		var db [8]byte
		binary.BigEndian.PutUint32(db[4:], sq<<8|1)
		if err := m.Write(uint64(uar)<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
			t.Fatal(err)
		}
		if err := m.HandleEvents(); err == nil {
			t.Fatal("CQ fault hidden")
		}
		if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 0 || m.objects[resourceKey{0x904, sq}].consumer != 0 {
			t.Fatal("failed CQ published TAG rule")
		}
		mem.failWrite = ^uint64(0)
		resetGTAQueue(t, m, sq)
		ringOwnedSQ(t, m, uar, sq)
		for _, e := range m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries {
			if e.flow.tag == nil || *e.flow.tag != 0x654321 {
				t.Fatal("retry tag wrong")
			}
		}
		if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 1 {
			t.Fatal("retry failed")
		}
		mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
		frame := ethernetFrame()
		rqn, tag, b, received, match, lookupErr := m.steerPacketTagged(packetMatch(frame), frame, 0xfedcba98, 0x123456)
		if lookupErr != nil {
			t.Fatal(lookupErr)
		}
		if _, err := m.dispatchReceive(m.objects[resourceKey{0x908, rqn}], received, tag, b, match, 0); err != nil {
			t.Fatal(err)
		}
		if binary.BigEndian.Uint32(mem.data[0x40078:]) != 0x654321 || binary.BigEndian.Uint32(mem.data[0x40064:]) != 0xfedcba98 {
			t.Fatal("CQ retry delivered wrong TAG/B")
		}

	})
	for _, which := range []string{"high-byte", "reserved", "delete-operand", "no-tag"} {
		t.Run(which, func(t *testing.T) {
			m, mem, _, uid, uar, sq, rtc, stc, _, _, _ := ownedNICGraph(t)
			tagSTC(t, m, uid, stc)
			userPostGTA(t, m, mem, uar, sq, tagWQE(sq, rtc, 0, 7, false))
			bad := tagWQE(sq, rtc, 2, 9, false)
			switch which {
			case "high-byte":
				bad[84] = 1
			case "reserved":
				bad[83] = 1
			case "delete-operand":
				bad = gtaWQE(sq, rtc, 2, true, ethernetFrame())
				bad[87] = 1
			case "no-tag":
				mustCommand(t, m, 0xa01, stcModify(uid, stc, 5, 0, 5, 0))
				binary.BigEndian.PutUint32(bad[28:], 5)
			}
			userPostGTA(t, m, mem, uar, sq, bad)
			if mem.data[0x4007f] != 0xd0 {
				t.Fatal("invalid TAG WQE succeeded")
			}
			for _, e := range m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries {
				if e.flow.tag == nil || *e.flow.tag != 7 {
					t.Fatal("invalid replacement changed tag")
				}
			}
		})
	}
}
func TestHWSTagDescriptorAndLegacy(t *testing.T) {
	m, _, _, uid, _, _, _, stc, _, _, _ := ownedNICGraph(t)
	for _, bad := range [][]byte{stcModify(uid, stc, 2, 0xc, 6, 0), stcModify(uid, stc, 2, 0xc, 5, 1)} {
		ownerStatus(t, m, 0xa01, bad, 16, 3)
	}
	for _, domain := range []byte{1, 0xb, 0xc} {
		in := hwsRequest(uid, hwsSTC, 0, 144)
		in[33] = domain
		id := mustCommand(t, m, 0xa00, in)
		ownerStatus(t, m, 0xa01, stcModify(uid, id, 0, 0xc, 5, 0), 16, 3)
	}
	// Preserve pure legacy semantics: nonterminal FTE tag ignored, terminal
	// tag returned. These are firmware-programmed tables, without HWS TAG.
	m, _, _, _, _, _, _, _, tir := ownedReceiveFixture(t)
	root := m.rootTable
	group := m.tables[root].entries[0].group
	del := make([]byte, 64)
	binary.BigEndian.PutUint32(del[20:], root)
	mustCommand(t, m, 0x938, del)
	next, ng := ownedTable(t, m, 0, 0, 1)
	jump := nicEntryJump(0, root, group, next)
	set(jump[64:], "flow_context", "flow_tag", 0xabcdef)
	mustCommand(t, m, 0x936, jump)
	for _, value := range []uint64{0, 0x123456} {
		rule := nicEntryJump(0, next, ng, tir)
		binary.BigEndian.PutUint32(rule[832:], 2<<24|tir)
		set(rule[64:], "flow_context", "flow_tag", value)
		mustCommand(t, m, 0x936, rule)
		_, tag, _, _, _, lookupErr := m.steerPacket(packetMatch(ethernetFrame()), ethernetFrame(), 0)
		if lookupErr != nil {
			t.Fatal(lookupErr)
		}
		if tag != uint32(value) {
			t.Fatalf("legacy tag%x want%x", tag, value)
		}
		d := make([]byte, 64)
		binary.BigEndian.PutUint32(d[20:], next)
		mustCommand(t, m, 0x938, d)
	}
}

func TestHWSTagAcrossTableJump(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, stc, target, root, group := ownedNICGraph(t)
	tagSTC(t, m, uid, stc)
	action := m.hwsLeaves[resourceKey{hwsSTC, stc}].actions[1]
	tir := binary.BigEndian.Uint32(action[32:36])
	next, ng := ownedTable(t, m, uid, 0, 2)
	rule := nicEntryJump(uid, next, ng, tir)
	binary.BigEndian.PutUint32(rule[832:], 2<<24|tir)
	mustCommand(t, m, 0x936, rule)
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x82, 3, next))
	mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
	userPostGTA(t, m, mem, uar, sq, tagWQE(sq, rtc, 0, 0xf12345, false))
	frame := vxlanFrame(innerTuple(false, false, 17, 1), true, false)
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(mem.data[0x40078:]) != 0xf12345 || !bytes.Equal(mem.data[0x64000:0x64000+len(frame)-6], frame[6:]) {
		t.Fatal("nonterminal TAG lost at subsequent table")
	}
}
func TestHWSTagFDBHairpinToNIC(t *testing.T) {
	m, mem, _, uid, uar, sq, nicRTC, _, nicTarget, nicRoot, nicGroup := ownedNICGraph(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	hpSQ, hpRQ := makeHairpinPair(t, m, uid, 16, 10)
	rid, _ := rssTable(t, m, uid, hpRQ, hpRQ)
	tir := mustCommand(t, m, 0x900, rssInput(uid, rid))
	rx, stc := fdbTIRGraph(t, m, uid, pd, 0xa, tir)
	tx, txstc := fdbTIRGraph(t, m, uid, pd, 0xb, 0)
	tagSTC(t, m, uid, stc)
	copyB := stcModify(uid, stc, 3, 5, 6, 0)
	copy(copyB[48:], []byte{0x30, 0x52, 0, 0, 0, 0x50, 0, 0})
	mustCommand(t, m, 0xa01, copyB)
	dest := stcVport(uid, txstc, 0x85, 0, m.managerVport(), false)
	binary.BigEndian.PutUint32(dest[12:], 1)
	mustCommand(t, m, 0xa01, dest)
	target := graphTable(t, m, uid, 1, true)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, rx, tx))
	root, group := ownedTable(t, m, 0, 4, 0)
	gtaRoot(t, m, root)
	counter := mustCommand(t, m, 0x939, make([]byte, 16))
	rule := append(entryJump(0, root, group, target), make([]byte, 8)...)
	set(rule[64:], "flow_context", "action", 12)
	set(rule[64:], "flow_context", "flow_counter_list_size", 1)
	binary.BigEndian.PutUint32(rule[840:], counter)
	mustCommand(t, m, 0x936, rule)
	mustCommand(t, m, 0x936, nicEntryJump(0, nicRoot, nicGroup, nicTarget))
	frame := ethernetFrame()
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, nicRTC, 0, false, frame))
	userPostGTA(t, m, mem, uar, sq, tagWQE(sq, rx, 2, 0x987654, true))
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, tx, 4, false, frame))
	var meta [32]byte
	binary.BigEndian.PutUint32(meta[24:], 0xfedcba98)
	if _, err := m.forwardSwitch(switchPacket{source: 0xffff, frame: frame, metadata: &meta}); err != nil {
		t.Fatal(err)
	}
	queued := m.objects[resourceKey{0x904, hpSQ}].hairpinPackets
	if len(queued) != 1 || queued[0].flowTag != 0x987654 || queued[0].registerB != 0xfedcba98 {
		t.Fatal("FDB tag/B lost before hairpin")
	}
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.objects[resourceKey{0x908, 1}].consumer != 1 || binary.BigEndian.Uint32(mem.data[0x400f8:]) != 0x987654 || binary.BigEndian.Uint32(mem.data[0x400e4:]) != 0xfedcba98 || m.flowCounters[counter].packets != 2 {
		t.Fatal("hairpin/TX/FDB/NIC tag/B/counter handoff failed")
	}
}
func TestHWSTagLegacyFDBVportIgnored(t *testing.T) {
	m, mem, _, _, _, _, _, _, _ := ownedReceiveFixture(t)
	root, group := ownedTable(t, m, 0, 4, 0)
	gtaRoot(t, m, root)
	rule := entryJump(0, root, group, 0)
	binary.BigEndian.PutUint32(rule[832:], uint32(m.managerVport()))
	set(rule[64:], "flow_context", "flow_tag", 0xabcdef)
	mustCommand(t, m, 0x936, rule)
	if _, err := m.forwardSwitch(switchPacket{source: 0xffff, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if m.objects[resourceKey{0x908, 1}].consumer != 1 || binary.BigEndian.Uint32(mem.data[0x40038:]) != 0 {
		t.Fatal("legacy vport mark leaked into NIC CQE")
	}
}
