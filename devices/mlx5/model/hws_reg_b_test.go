// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestHWSRegBCapturedCopyCQMetadata(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, stc, target, root, group := ownedNICGraph(t)
	st := stcModify(uid, stc, 5, 5, 6, 0)
	copy(st[48:], []byte{0x30, 0x52, 0, 0, 0, 0x50, 0, 0})
	mustCommand(t, m, 0xa01, st)
	// Kernel entry sets C1; queued userspace RTC copies it into B after attachment.
	mh := metadataAlloc(0, 0, 0xfedcba98)
	mh[12] = 0
	binary.BigEndian.PutUint16(mh[16:], 0x1052)
	hid := mustCommand(t, m, 0x940, mh)
	jump := nicEntryJump(0, root, group, target)
	set(jump[64:], "flow_context", "action", 0x44)
	set(jump[64:], "flow_context", "modify_header_id", uint64(hid))
	mustCommand(t, m, 0x936, jump)
	w := gtaWQE(sq, rtc, 0, false, ethernetFrame())
	binary.BigEndian.PutUint32(w[20:], 3<<29)
	binary.BigEndian.PutUint32(w[32:], 5)
	clear(w[36:40])
	userPostGTA(t, m, mem, uar, sq, w)
	frame := ethernetFrame()
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if got := binary.BigEndian.Uint32(mem.data[0x40064:]); got != 0xfedcba98 {
		t.Fatalf("CQ metadata %08x", got)
	}
	if binary.BigEndian.Uint32(mem.data[0x40078:]) != 0 {
		t.Fatal("B aliased flow tag")
	}
	if !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) {
		t.Fatal("packet modified")
	}
	// Replace COPY with a plain TIR rule: no register value may leak to next packet.
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, true, frame))
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, false, frame))
	binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
	copy(mem.data[0x52010:0x52020], mem.data[0x52000:0x52010])
	binary.BigEndian.PutUint32(mem.data[0x32000:], 2)
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if got := binary.BigEndian.Uint32(mem.data[0x40024:]); got != 0 {
		t.Fatalf("B leaked %08x", got)
	}
}

func TestHWSRegBFDBCopyPreservesC1AndMetadata(t *testing.T) {
	m, mem, _, uid, pd, _, _, rq, _ := ownedReceiveFixture(t)
	sq := uint32(1)
	uar := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "uar_page")
	ri := rtcRequest(t, m, uid, 0xc)
	binary.BigEndian.PutUint32(ri[32:], pd)
	st := hwsRequest(uid, hwsSTC, 0, 144)
	st[12], st[33] = 3, 0xc
	sid := mustCommand(t, m, 0xa00, st)
	binary.BigEndian.PutUint32(ri[48:], sid)
	for i, pos := range []byte{0, 3, 5, 6, 7} {
		a := byte(0)
		if i == 1 {
			a = 0x84
		}
		mustCommand(t, m, 0xa01, stcModify(uid, sid, uint32(i), a, pos, 0))
	}
	copySTC := stcModify(uid, sid, 5, 5, 6, 0)
	copy(copySTC[48:], []byte{0x30, 0x52, 0, 0, 0, 0x50, 0, 0})
	ri[32] |= 0x10 // RTC ALWAYS reparses after COPY.
	mustCommand(t, m, 0xa01, copySTC)
	rtc := mustCommand(t, m, 0xa00, ri)
	table := graphTable(t, m, uid, 1, true)
	mustCommand(t, m, 0x93c, rtcBind(uid, table, rtc, rtc))
	root, group := ownedTable(t, m, 0, 4, 0)
	gtaRoot(t, m, root)
	mustCommand(t, m, 0x936, entryJump(0, root, group, table))
	w := gtaWQE(sq, rtc, 0, false, ethernetFrame())
	binary.BigEndian.PutUint32(w[20:], 3<<29)
	binary.BigEndian.PutUint32(w[32:], 5)
	clear(w[36:40])
	userPostGTA(t, m, mem, uar, sq, w)
	var metadata [32]byte
	binary.BigEndian.PutUint32(metadata[24:], 0xf1e2d3c4)
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame(), metadata: &metadata}); err != nil {
		t.Fatal(err)
	}
	if m.objects[resourceKey{0x908, rq}].consumer != 1 || binary.BigEndian.Uint32(mem.data[0x40064:]) != 0xf1e2d3c4 {
		t.Fatal("FDB B lost through reparse/manager/NIC receive")
	}
	if binary.BigEndian.Uint32(metadata[24:]) != 0xf1e2d3c4 {
		t.Fatal("source C1 changed")
	}
	if _, _, end, lookupErr := m.walkFlowResult(root, switchMatch(switchPacket{source: 0, frame: ethernetFrame(), metadata: &metadata}), nil); lookupErr == nil || end != flowInvalid {
		t.Logf("lookup diagnostic: %v", lookupErr)
		t.Fatal("read-only walker executed B copy")
	}
	for _, at := range []int{49, 50, 51, 52, 54, 55} {
		bad := bytes.Clone(copySTC)
		bad[at] ^= 1
		ownerStatus(t, m, 0xa01, bad, 16, 3)
	}
}

func TestHWSRegBCQFullRetryAndIndependentMark(t *testing.T) {
	m, mem, _, _, _, _, _, rqn, _ := ownedReceiveFixture(t)
	rq := m.objects[resourceKey{0x908, rqn}]
	cq := m.cqs[1]
	cq.producer = 4 // Four-entry CQ, consumer0: nothing can be published.
	before := bytes.Clone(mem.data[0x40000:0x40100])
	if consumed, err := m.receiveMetadata(rq, ethernetFrame(), 0xabcdef, 0xfeedbeef); err != nil || consumed {
		t.Fatalf("CQ full receive %v %v", consumed, err)
	}
	if rq.consumer != 0 || !bytes.Equal(before, mem.data[0x40000:0x40100]) {
		t.Fatal("blocked completion changed state")
	}
	binary.BigEndian.PutUint32(mem.data[0x30000:], 4)
	if consumed, err := m.receiveMetadata(rq, ethernetFrame(), 0xabcdef, 0xfeedbeef); err != nil || !consumed {
		t.Fatalf("retry %v %v", consumed, err)
	}
	if binary.BigEndian.Uint32(mem.data[0x40024:]) != 0xfeedbeef || binary.BigEndian.Uint32(mem.data[0x40038:]) != 0xabcdef {
		t.Fatal("B32 and mark not independent")
	}
}

func TestHWSRegBTXRetryState(t *testing.T) {
	m, mem, _, uid, uar, sq, rtc, target, sid, _, _ := txFixture(t)
	st := stcModify(uid, sid, 5, 5, 6, 0)
	copy(st[48:], []byte{0x30, 0x52, 0, 0, 0, 0x50, 0, 0})
	mustCommand(t, m, 0xa01, st)
	// Program C1 at the trusted TX entry and let actual queued HWS COPY produce B.
	root := m.txRoot
	group := m.tables[root].entries[0].group
	mh := metadataAlloc(0, 0, 0xcafebabe)
	mh[12] = 1
	binary.BigEndian.PutUint16(mh[16:], 0x1052)
	hid := mustCommand(t, m, 0x940, mh)
	jump := entryJump(0, root, group, target)
	jump[16] = 1
	set(jump[64:], "flow_context", "action", 0x44)
	set(jump[64:], "flow_context", "modify_header_id", uint64(hid))
	binary.BigEndian.PutUint16(jump[6:], 1)
	jump[27] = 1
	mustCommand(t, m, 0x936, jump)
	w := gtaWQE(sq, rtc, 0, false, ethernetFrame())
	binary.BigEndian.PutUint32(w[20:], 3<<29)
	binary.BigEndian.PutUint32(w[32:], 5)
	clear(w[36:40])
	userPostGTA(t, m, mem, uar, sq, w)
	frames, evals := m.steerTransmit([][]byte{ethernetFrame()})
	if len(evals) != 1 || evals[0].registerB != 0xcafebabe {
		t.Fatal("TX B missing")
	}
	if !m.enqueueSwitchMetadata(0, 0, frames[0], &evals[0].metadata, evals[0].registerB) {
		t.Fatal("enqueue failed")
	}
	q := m.switchFlows[flowKeyFor(frames[0])]
	if q.packets[0].registerB != 0xcafebabe || binary.BigEndian.Uint32(q.packets[0].queuedMetadata[24:]) != 0xcafebabe {
		t.Fatal("TX metadata lost in queued retry state")
	}
}
