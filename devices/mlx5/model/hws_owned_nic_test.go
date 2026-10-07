// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func ownedNICGraph(t *testing.T) (*Model, *memory, *testLink, uint16, uint32, uint32, uint32, uint32, uint32, uint32, uint32) {
	t.Helper()
	m, mem, link, uid, pd, _, _, _, tir := ownedReceiveFixture(t)
	sqn := uint32(1)
	uar := get32(m.objects[resourceKey{0x904, sqn}].context[48:], "wq", "uar_page")
	root := m.rootTable
	group := m.tables[root].entries[0].group
	revoke := make([]byte, 64)
	binary.BigEndian.PutUint32(revoke[20:], root)
	mustCommand(t, m, 0x938, revoke)
	ste := hwsRequest(uid, hwsSTE, 0, 144)
	ste[12] = 3
	steID := mustCommand(t, m, 0xa00, ste)
	stc := hwsRequest(uid, hwsSTC, 0, 144)
	stc[12] = 3
	stcID := mustCommand(t, m, 0xa00, stc)
	for i, pos := range []byte{0, 3, 5, 6, 7} {
		action := byte(0)
		dest := uint32(0)
		if i == 1 {
			action = 0x81
			dest = tir
		}
		mustCommand(t, m, 0xa01, stcModify(uid, stcID, uint32(i), action, pos, dest))
	}
	def := hwsRequest(uid, hwsDefiner, 0, 144)
	def[35] = 61
	did := mustCommand(t, m, 0xa00, def)
	in := hwsRequest(uid, hwsRTC, 0, 144)
	binary.BigEndian.PutUint32(in[32:], pd)
	in[32] |= 0x10
	in[39], in[40] = 2, 4
	binary.BigEndian.PutUint32(in[44:], did)
	binary.BigEndian.PutUint32(in[48:], stcID)
	binary.BigEndian.PutUint32(in[52:], steID)
	rtc := mustCommand(t, m, 0xa00, in)
	table := steeringRequest(uid, 64)
	table[25], table[26] = 1, 0x80
	target := mustCommand(t, m, 0x930, table)
	bind := rtcBind(uid, target, rtc, 0)
	bind[16] = 0
	mustCommand(t, m, 0x93c, bind)
	return m, mem, link, uid, uar, sqn, rtc, stcID, target, root, group
}
func nicEntryJump(uid uint16, root, group, target uint32) []byte {
	in := entryJump(uid, root, group, target)
	in[16] = 0
	return in
}
func TestHWSOwnedNICQueuedEntryAndRevocation(t *testing.T) {
	m, mem, link, uid, uar, sqn, rtc, _, target, root, group := ownedNICGraph(t)
	frame := ethernetFrame()
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 0, false, frame))
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[1].producer != 1 {
		t.Fatal("unattached graph received packet")
	}
	mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if mem.data[0x4007f] != 0x20 || !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) || !bytes.Equal(mem.data[0x64000:0x64036], frame[6:]) {
		t.Fatal("authorized UID NIC graph did not deliver translated receive")
	}
	destroy := steeringRequest(uid, 64)
	binary.BigEndian.PutUint32(destroy[20:], target)
	assertDestroyReference(t, m, 0x931, destroy)
	revoke := make([]byte, 64)
	binary.BigEndian.PutUint32(revoke[20:], root)
	mustCommand(t, m, 0x938, revoke)
	// Keep another valid receive posted: revocation must stop steering, not
	// merely encounter an empty RQ or full CQ.
	copy(mem.data[0x52010:0x52020], mem.data[0x52000:0x52010])
	binary.BigEndian.PutUint32(mem.data[0x32000:], 2)
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[1].producer != 2 {
		t.Fatal("revoked NIC attachment received packet")
	}
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 2, true, frame))
	mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[1].producer != 3 {
		t.Fatal("deleted NIC rule received packet")
	}
	if m.rootTable != root || m.tables[root].owner != 0 {
		t.Fatal("UID graph replaced kernel root")
	}
}

func TestHWSOwnedNICEditedReparseReceive(t *testing.T) {
	m, mem, link, uid, uar, sqn, rtc, stc, target, root, group := ownedNICGraph(t)
	def := hwsRequest(uid, hwsDefiner, 0, 144)
	def[35] = 61
	def[67], def[66], def[143], def[142] = 6, 7, 0xff, 0xff
	did := mustCommand(t, m, 0xa00, def)
	create := hwsRequest(uid, hwsRTC, 0, 144)
	copy(create[16:], m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[:])
	binary.BigEndian.PutUint32(create[44:], did)
	binary.BigEndian.PutUint32(create[56:], 4)
	nextRTC := mustCommand(t, m, 0xa00, create)
	table := steeringRequest(uid, 64)
	table[25], table[26] = 2, 0x80
	next := mustCommand(t, m, 0x930, table)
	bind := rtcBind(uid, next, nextRTC, 0)
	bind[16] = 0
	mustCommand(t, m, 0x93c, bind)
	mustCommand(t, m, 0xa01, etherTypeSTC(uid, stc, 5, 0))
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 6, 0x82, 3, next))
	frame := ethernetFrame()
	binary.BigEndian.PutUint16(frame[12:], 0x88b5)
	binary.BigEndian.PutUint16(frame[16:], 0x88f7)
	original := bytes.Clone(frame)
	down := gtaWQE(sqn, nextRTC, 0, false, frame)
	clear(down[96:])
	down[127], down[126] = 0x88, 0xf7
	userPostGTA(t, m, mem, uar, sqn, down)
	edit := gtaWQE(sqn, rtc, 2, false, frame)
	binary.BigEndian.PutUint32(edit[20:], 3<<29)
	binary.BigEndian.PutUint32(edit[24:], 6)
	binary.BigEndian.PutUint32(edit[32:], 5)
	binary.BigEndian.PutUint32(edit[36:], 0)
	binary.BigEndian.PutUint32(edit[92:], 0x8100)
	userPostGTA(t, m, mem, uar, sqn, edit)
	mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	want := bytes.Clone(frame)
	binary.BigEndian.PutUint16(want[12:], 0x8100)
	got := append(bytes.Clone(mem.data[0x60ffa:0x61000]), mem.data[0x64000:0x64036]...)
	if mem.data[0x400bf] != 0x20 || !bytes.Equal(got, want) || !bytes.Equal(frame, original) {
		t.Fatal("queued UID edit/reparse failed translated DMA or changed unrelated bytes")
	}
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 4, true, frame))
	binary.BigEndian.PutUint32(mem.data[0x30000:], 4)
	copy(mem.data[0x52010:0x52020], mem.data[0x52000:0x52010])
	binary.BigEndian.PutUint32(mem.data[0x32000:], 2)
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[1].producer != 4 {
		t.Fatal("deleted edit continued receiving despite available CQ/RQ")
	}
}

func TestHWSOwnedNICEntryIsolationAndAtomicity(t *testing.T) {
	m, _, _, uid, _, _, rtc, stc, target, root, group := ownedNICGraph(t)
	valid := nicEntryJump(0, root, group, target)
	mustCommand(t, m, 0x936, valid)
	valid[7], valid[27] = 1, 4
	for _, at := range []int{4, 8, 14, 17, 24, 28, 836, 837, 838, 839} {
		bad := bytes.Clone(valid)
		bad[at] ^= 0x80
		ownerStatus(t, m, 0x936, bad, 16, 3)
		if m.tables[root].entries[0].destination != target {
			t.Fatal("malformed entry changed live attachment")
		}
	}
	other := steeringUID(t, m)
	for _, caller := range []uint16{uid, other} {
		ownerStatus(t, m, 0x936, nicEntryJump(caller, root, group, target), 16, 3)
		in := steeringRequest(caller, 64)
		binary.BigEndian.PutUint32(in[20:], target)
		ownerStatus(t, m, 0x92f, in, 16, 2)
	}
	foreign, fg := ownedTable(t, m, other, 0, 0)
	ownerStatus(t, m, 0x936, nicEntryJump(other, foreign, fg, target), 16, 3)
	fdb, gg := ownedTable(t, m, 0, 4, 0)
	ownerStatus(t, m, 0x936, entryJump(0, fdb, gg, target), 16, 3)
	// Neither a foreign RTC binding nor an FDB TIR action may borrow this graph.
	badBind := rtcBind(other, target, rtc, 0)
	badBind[16] = 0
	ownerStatus(t, m, 0x93c, badBind, 16, 3)
	ownerStatus(t, m, 0xa01, stcModify(other, stc, 1, 0x83, 3, 0), 16, 3)
	ownerStatus(t, m, 0xa01, stcModify(uid, stc, 5, 0x84, 3, 0), 16, 0)
	m.resetResources()
	if len(m.hwsLeaves) != 0 || len(m.registeredKeys) != 0 || m.rootTable != 0 {
		t.Fatal("reset retained owned NIC state")
	}
}

func TestHWSOwnedNICWrongPDAndPAKey(t *testing.T) {
	m, mem, link, uid, uar, sqn, rtc, stc, target, root, group := ownedNICGraph(t)
	action := m.hwsLeaves[resourceKey{hwsSTC, stc}].actions[1]
	oldTIR := binary.BigEndian.Uint32(action[32:36])
	otherPD := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
	rq := steeringRequest(uid, 280)
	copy(rq[32:], m.objects[resourceKey{0x908, 1}].context)
	set(rq[32:], "rqc", "state", 0)
	set(rq[80:], "wq", "pd", uint64(otherPD))
	set(rq[80:], "wq", "dbr_addr", 0x33000)
	binary.BigEndian.PutUint64(rq[272:], 0x53000)
	otherRQ := mustCommand(t, m, 0x908, rq)
	tir := steeringRequest(uid, 272)
	copy(tir[32:], m.objects[resourceKey{0x900, oldTIR}].context)
	set(tir[32:], "tirc", "inline_rqn", uint64(otherRQ))
	otherTIR := mustCommand(t, m, 0x900, tir)
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x81, 3, otherTIR))
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 0, false, ethernetFrame()))
	if mem.data[0x4003f] != 0xd0 || len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 0 {
		t.Fatal("queued TIR action crossed protection domains")
	}
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x81, 3, oldTIR))
	state := steeringRequest(uid, 272)
	binary.BigEndian.PutUint32(state[8:], sqn)
	state[8] |= 0x30
	mustCommand(t, m, 0x905, state)
	state[8] = 0
	set(state[32:], "sqc", "state", 1)
	mustCommand(t, m, 0x905, state)
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 0, false, ethernetFrame()))
	if mem.data[0x4007f] != 0 {
		t.Fatal("valid action did not recover after PD rejection")
	}
	// Even an attached, valid user HWS graph cannot turn a kernel PA key into
	// a writable userspace receive mapping.
	pd := get32(m.objects[resourceKey{0x904, sqn}].context[48:], "wq", "pd")
	key := make([]byte, 272)
	for name, v := range map[string]uint64{"pd": uint64(pd), "qpn": 0xffffff, "lw": 1, "length64": 1, "mkey_7_0": 0x44} {
		set(key[16:80], "mkc", name, v)
	}
	kid := mustCommand(t, m, 0x200, key)
	postOwnedReceive(mem, kid<<8|0x44, 0x60000)
	mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
	link.rx = append(link.rx, ethernetFrame())
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if mem.data[0x400bf] != 0xe0 || mem.data[0x400b7] != 4 || !allZero(mem.data[0x60000:0x65000]) {
		t.Fatal("HWS graph bypassed registered receive protection")
	}
}
