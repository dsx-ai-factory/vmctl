// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func regACopy(uid uint16, kind byte) []byte {
	in := steeringRequest(uid, 24)
	in[12], in[15] = kind, 1
	copy(in[16:], []byte{0x30, 0x49, 0, 0, 0, 0x52, 0, 0}) // captured ROOT|NIC_TX49
	return in
}
func rootACopy(t *testing.T, m *Model) (uint32, uint32, []byte) {
	t.Helper()
	root := m.txRoot
	var group uint32
	for id := range m.tables[root].groups {
		group = id
	}
	del := make([]byte, 64)
	del[16] = 1
	binary.BigEndian.PutUint32(del[20:], root)
	mustCommand(t, m, 0x938, del)
	header := mustCommand(t, m, 0x940, regACopy(0, 1))
	counter := mustCommand(t, m, 0x939, make([]byte, 16))
	rule := make([]byte, 840)
	rule[16] = 1
	binary.BigEndian.PutUint32(rule[20:], root)
	set(rule[64:], "flow_context", "group_id", uint64(group))
	set(rule[64:], "flow_context", "action", 0x49)
	set(rule[64:], "flow_context", "modify_header_id", uint64(header))
	set(rule[64:], "flow_context", "flow_counter_list_size", 1)
	binary.BigEndian.PutUint32(rule[832:], counter)
	mustCommand(t, m, 0x936, rule)
	ownerStatus(t, m, 0x941, resourceIn(0, header), 16, 6)
	return header, counter, del
}
func postRegASend(t *testing.T, m *Model, mem *memory, sq, key uint32, index uint16, a uint32, frame []byte, tso bool) {
	t.Helper()
	copy(mem.data[0x80000:], frame)
	w := mem.data[0x70000+int(index%4)*64 : 0x70000+int(index%4)*64+64]
	clear(w)
	w[3], w[11] = 0xa, 8
	binary.BigEndian.PutUint16(w[1:], index)
	binary.BigEndian.PutUint32(w[4:], sq<<8|3)
	if tso {
		w[3] = 0xe
		binary.BigEndian.PutUint16(w[22:], 40)
	}
	binary.BigEndian.PutUint32(w[24:], a)
	binary.BigEndian.PutUint32(w[32:], uint32(len(frame)))
	binary.BigEndian.PutUint32(w[36:], key)
	binary.BigEndian.PutUint64(w[40:], 0x80000)
	binary.BigEndian.PutUint32(mem.data[0x33014:], uint32(index)+1)
	ringSend(t, m, sq)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
}
func regAFDB(t *testing.T, m *Model, value uint32) {
	t.Helper()
	in := make([]byte, 64)
	in[16] = 4
	fdb := mustCommand(t, m, 0x930, in)
	g := make([]byte, 1024)
	g[16], g[63] = 4, 8
	binary.BigEndian.PutUint32(g[20:], fdb)
	binary.BigEndian.PutUint32(g[64+232:], 0xffffffff)
	group := mustCommand(t, m, 0x933, g)
	rule := entryJump(0, fdb, group, 0)
	binary.BigEndian.PutUint32(section(rule[64:], "flow_context", "match_value")[232:], value)
	binary.BigEndian.PutUint32(rule[832:], 0xffff)
	mustCommand(t, m, 0x936, rule)
	gtaRoot(t, m, fdb)
}
func TestRootRegASendAndTSO(t *testing.T) {
	for _, tso := range []bool{false, true} {
		for _, a := range []uint32{0, 0xfedcba98} {
			m, mem, link, _, _, _, _, _, _, sq, key := txFixture(t)
			_, counter, _ := rootACopy(t, m)
			regAFDB(t, m, a)
			frame := ethernetFrame()
			count := 1
			if tso {
				frame = make([]byte, 154)
				copy(frame, ethernetFrame()[:14])
				binary.BigEndian.PutUint16(frame[12:], 0x800)
				frame[14], frame[23], frame[46] = 0x45, 6, 0x50
				binary.BigEndian.PutUint16(frame[16:], 140)
				count = 3
			}
			postRegASend(t, m, mem, sq, key, 0, a, frame, tso)
			if len(link.tx) != count || m.cqs[2].producer != 1 || m.flowCounters[counter].packets != uint64(count) {
				t.Fatal("WQE REG_A did not select FDB for every SEND/TSO frame")
			}
			if !tso && !bytes.Equal(link.tx[0], frame) {
				t.Fatal("metadata changed bytes")
			}
			postRegASend(t, m, mem, sq, key, 1, a^1, frame, tso)
			if len(link.tx) != count || m.cqs[2].producer != 2 {
				t.Fatal("REG_A leaked or FDB ignored C1")
			}
		}
	}
}
func TestRootRegARetryAndValidation(t *testing.T) {
	m, mem, link, uid, _, _, _, _, _, sq, key := txFixture(t)
	header, counter, del := rootACopy(t, m)
	frame := ethernetFrame()
	link.blocked = true
	postRegASend(t, m, mem, sq, key, 0, 0x87654321, frame, false)
	obj := m.objects[resourceKey{0x904, sq}]
	if len(obj.pendingTX) != 1 || binary.BigEndian.Uint32(obj.pendingTX[0].metadata[24:]) != 0x87654321 || m.cqs[2].producer != 0 || m.flowCounters[counter].packets != 0 {
		t.Fatal("pending metadata/counter changed")
	}
	// Retry must not re-read a modified WQE or execute a now-deleted COPY.
	binary.BigEndian.PutUint32(mem.data[0x70018:], 0x11223344)
	mustCommand(t, m, 0x938, del)
	mustCommand(t, m, 0x941, resourceIn(0, header))
	ringSend(t, m, sq)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if binary.BigEndian.Uint32(obj.pendingTX[0].metadata[24:]) != 0x87654321 {
		t.Fatal("retry reread REG_A")
	}
	link.blocked = false
	ringSend(t, m, sq)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) || m.cqs[2].producer != 1 || m.flowCounters[counter].packets != 1 {
		t.Fatal("retry completion/counter replay")
	}
	for _, kind := range []byte{0, 3, 4} {
		ownerStatus(t, m, 0x940, regACopy(0, kind), 16, 3)
	}
	for _, at := range []int{16, 17, 18, 19, 20, 21, 22, 23} {
		bad := regACopy(uid, 1)
		bad[at] ^= 1
		ownerStatus(t, m, 0x940, bad, 16, 3)
	}
	id := mustCommand(t, m, 0x940, regACopy(uid, 1))
	ownerStatus(t, m, 0x941, resourceIn(steeringUID(t, m), id), 16, 3)
	bad := regACopy(uid, 1)
	bad = append(bad, regACopy(uid, 1)[16:]...)
	bad[15] = 2
	bad[24] = 0x10
	before := len(m.modifyHeaders)
	ownerStatus(t, m, 0x940, bad, 16, 3)
	if len(m.modifyHeaders) != before {
		t.Fatal("unsupported second action partially allocated")
	}
}

func TestRootRegAHairpinFullWidthRoundTrip(t *testing.T) {
	m, mem, _, uid, uar, sq, nicRTC, _, nicTarget, nicRoot, nicGroup := ownedNICGraph(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	hpSQ, hpRQ := makeHairpinPair(t, m, uid, 16, 10)
	rid, _ := rssTable(t, m, uid, hpRQ, hpRQ)
	tir := mustCommand(t, m, 0x900, rssInput(uid, rid))
	rx, stc := fdbTIRGraph(t, m, uid, pd, 0xa, tir)
	tx, txstc := fdbTIRGraph(t, m, uid, pd, 0xb, 0)
	// Match restored C1 after hairpin TX, not the stale incoming C1.
	def := hwsRequest(uid, hwsDefiner, 0, 144)
	def[35], def[51] = 61, 149
	binary.BigEndian.PutUint32(def[132:], 0xffffffff)
	did := mustCommand(t, m, 0xa00, def)
	ri := hwsRequest(uid, hwsRTC, 0, 144)
	copy(ri[16:], m.hwsLeaves[resourceKey{hwsRTC, tx}].context[:])
	binary.BigEndian.PutUint32(ri[44:], did)
	tx = mustCommand(t, m, 0xa00, ri)
	// Clear C1 before the captured COPY so stale C metadata cannot pass.
	txRoot, tg := ownedTable(t, m, 0, 1, 0)
	mh := regACopy(0, 1)
	mh = append(mh, mh[16:]...)
	mh[15] = 2
	copy(mh[16:24], []byte{0x10, 0x52, 0, 0, 0, 0, 0, 0})
	hid := mustCommand(t, m, 0x940, mh)
	r := make([]byte, 832)
	r[16] = 1
	binary.BigEndian.PutUint32(r[20:], txRoot)
	set(r[64:], "flow_context", "group_id", uint64(tg))
	set(r[64:], "flow_context", "action", 0x41)
	set(r[64:], "flow_context", "modify_header_id", uint64(hid))
	mustCommand(t, m, 0x936, r)
	rootIn := make([]byte, 64)
	rootIn[16] = 1
	binary.BigEndian.PutUint32(rootIn[20:], txRoot)
	mustCommand(t, m, 0x92f, rootIn)
	if _, _, end, lookupErr := m.walkFlowResult(txRoot, packetMatch(ethernetFrame()), nil); lookupErr == nil || end != flowInvalid {
		t.Logf("lookup diagnostic: %v", lookupErr)
		t.Fatal("read-only walker consumed typed REG_A")
	}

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
	down := gtaWQE(sq, tx, 4, false, frame)
	clear(down[96:])
	binary.BigEndian.PutUint32(down[116:], 0xfedcba98)
	userPostGTA(t, m, mem, uar, sq, down)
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
