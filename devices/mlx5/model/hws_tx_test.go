// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
)

func txTable(t *testing.T, m *Model, uid uint16, level byte) uint32 {
	in := steeringRequest(uid, 64)
	in[16], in[25], in[26] = 1, level, 0x80
	return mustCommand(t, m, 0x930, in)
}
func txBind(uid uint16, table, rtc uint32) []byte {
	in := rtcBind(uid, table, rtc, 0)
	in[16] = 1
	return in
}
func txFixture(t *testing.T) (*Model, *memory, *testLink, uint16, uint32, uint32, uint32, uint32, uint32, uint32, uint32) {
	m, mem, uid, uar, _, sq, _ := devxQueueFixture(t)
	ri := rtcRequest(t, m, uid, 1)
	binary.BigEndian.PutUint32(ri[32:], get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd"))
	st := hwsRequest(uid, hwsSTC, 0, 144)
	st[12], st[33] = 3, 1
	sid := mustCommand(t, m, 0xa00, st)
	binary.BigEndian.PutUint32(ri[48:], sid)
	for i, pos := range []byte{0, 3, 5, 6, 7} {
		action := byte(0)
		if i == 1 {
			action = 0x84
		}
		mustCommand(t, m, 0xa01, stcModify(uid, sid, uint32(i), action, pos, 0))
	}
	rtc := mustCommand(t, m, 0xa00, ri)
	target := txTable(t, m, uid, 1)
	mustCommand(t, m, 0x93c, txBind(uid, target, rtc))
	root, group := ownedTable(t, m, 0, 1, 0)
	jump := entryJump(0, root, group, target)
	jump[16] = 1
	mustCommand(t, m, 0x936, jump)
	r := make([]byte, 64)
	r[16] = 1
	binary.BigEndian.PutUint32(r[20:], root)
	mustCommand(t, m, 0x92f, r)
	pd := mustCommand(t, m, 0x800, make([]byte, 16))
	keyin := make([]byte, 272)
	for name, v := range map[string]uint64{"pd": uint64(pd), "qpn": 0xffffff, "lr": 1, "lw": 1, "length64": 1, "mkey_7_0": 0x44} {
		set(keyin[16:80], "mkc", name, v)
	}
	key := mustCommand(t, m, 0x200, keyin)<<8 | 0x44
	ci := make([]byte, 280)
	for name, v := range map[string]uint64{"log_cq_size": 2, "uar_page": 2, "c_eqn_or_apu_element": 1, "dbr_addr": 0x33000} {
		set(ci[16:80], "cqc", name, v)
	}
	binary.BigEndian.PutUint64(ci[272:], 0x42000)
	cq := mustCommand(t, m, 0x400, ci)
	qi := make([]byte, 280)
	set(qi[32:], "sqc", "cqn", uint64(cq))
	for name, v := range map[string]uint64{"pd": uint64(pd), "uar_page": 2, "wq_type": 1, "log_wq_stride": 6, "log_wq_sz": 2, "dbr_addr": 0x33010} {
		set(qi[80:], "wq", name, v)
	}
	binary.BigEndian.PutUint64(qi[272:], 0x70000)
	wireSQ := mustCommand(t, m, 0x904, qi)
	ready := make([]byte, 272)
	binary.BigEndian.PutUint32(ready[8:], wireSQ)
	set(ready[32:], "sqc", "state", 1)
	mustCommand(t, m, 0x905, ready)
	link := &testLink{}
	m.SetPacketLink(link)
	m.port.admin, m.port.vportAdmin, m.port.eswAdmin = 1, 1, 1
	return m, mem, link, uid, uar, sq, rtc, target, sid, wireSQ, key
}
func postTX(t *testing.T, m *Model, mem *memory, sq, key uint32, index uint16, frame []byte) {
	copy(mem.data[0x80000:], frame)
	w := mem.data[0x70000+int(index%4)*64 : 0x70000+int(index%4)*64+64]
	clear(w)
	w[3], w[11] = 0xa, 8
	binary.BigEndian.PutUint16(w[1:], index)
	binary.BigEndian.PutUint32(w[4:], sq<<8|3)
	binary.BigEndian.PutUint32(w[32:], uint32(len(frame)))
	binary.BigEndian.PutUint32(w[36:], key)
	binary.BigEndian.PutUint64(w[40:], 0x80000)
	binary.BigEndian.PutUint32(mem.data[0x33014:], uint32(index)+1)
	ringSend(t, m, sq)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
}
func TestHWSNICTransmitMetadataAndRetry(t *testing.T) {
	for _, field := range []uint16{0x53, 0x54, 0x55, 0x56, 0x57, 0x58} {
		t.Run(fmt.Sprintf("%x", field), func(t *testing.T) {
			m, mem, link, uid, uar, sq, rtc, _, sid, wireSQ, key := txFixture(t)
			frame := ethernetFrame()
			leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
			next := txTable(t, m, uid, 2)
			def := hwsRequest(uid, hwsDefiner, 0, 144)
			def[35] = 61
			def[51] = map[uint16]byte{0x53: 146, 0x54: 147, 0x55: 144, 0x56: 145, 0x57: 142, 0x58: 143}[field]
			binary.BigEndian.PutUint32(def[132:], 0xffffffff)
			did := mustCommand(t, m, 0xa00, def)
			ri := hwsRequest(uid, hwsRTC, 0, 144)
			copy(ri[16:], leaf.context[:])
			binary.BigEndian.PutUint32(ri[44:], did)
			nrtc := mustCommand(t, m, 0xa00, ri)
			mustCommand(t, m, 0x93c, txBind(uid, next, nrtc))
			dropTable, dropGroup := ownedTable(t, m, uid, 1, 3)
			drop := steeringRequest(uid, 832)
			drop[16] = 1
			binary.BigEndian.PutUint32(drop[20:], dropTable)
			set(drop[64:], "flow_context", "group_id", uint64(dropGroup))
			set(drop[64:], "flow_context", "action", 2)
			mustCommand(t, m, 0x936, drop)
			miss := missModify(uid, next, 1, dropTable, 0, 0)
			miss[16] = 1
			mustCommand(t, m, 0x93c, miss)

			st := stcModify(uid, sid, 5, 6, 6, 0)
			binary.BigEndian.PutUint16(st[48:], 0x1000|field)
			mustCommand(t, m, 0xa01, st)
			mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x82, 3, next))
			down := gtaWQE(sq, nrtc, 0, false, frame)
			clear(down[96:])
			binary.BigEndian.PutUint32(down[116:], 0x12345678)
			userPostGTA(t, m, mem, uar, sq, down)
			edit := gtaWQE(sq, rtc, 2, false, frame)
			binary.BigEndian.PutUint32(edit[20:], 3<<29)
			binary.BigEndian.PutUint32(edit[24:], 6)
			binary.BigEndian.PutUint32(edit[32:], 5)
			clear(edit[36:40])
			binary.BigEndian.PutUint32(edit[92:], 0x12345678)
			userPostGTA(t, m, mem, uar, sq, edit)
			link.blocked = true
			postTX(t, m, mem, wireSQ, key, 0, frame)
			if len(link.tx) != 0 || m.cqs[2].producer != 0 || len(m.objects[resourceKey{0x904, wireSQ}].pending) != 1 {
				t.Fatal("TX backpressure completion")
			}
			// Deleting the rule during retry must not rerun steering for this packet.
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, true, frame))
			link.blocked = false
			ringSend(t, m, wireSQ)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) || m.cqs[2].producer != 1 {
				t.Fatal("TX retry lost evaluated packet")
			}
			postTX(t, m, mem, wireSQ, key, 1, frame)
			if len(link.tx) != 2 || m.cqs[2].producer != 2 {
				t.Fatal("TX default miss did not continue to wire")
			}
		})
	}
}
func TestHWSNICTransmitDropOwnershipAndRootRevocation(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, target, sid, wireSQ, key := txFixture(t)
	frame := ethernetFrame()
	root := m.txRoot
	if m.rootTable != 0 || m.fdbRoot != 0 || root == 0 {
		t.Fatal("TX root overwrote another namespace")
	}
	badRoot := steeringRequest(uid, 64)
	badRoot[16] = 1
	binary.BigEndian.PutUint32(badRoot[20:], target)
	ownerStatus(t, m, 0x92f, badRoot, 16, 2)
	bad := txBind(uid, target, rtc)
	binary.BigEndian.PutUint32(bad[52:], rtc)
	ownerStatus(t, m, 0x93c, bad, 16, 3)
	ownerStatus(t, m, 0xa01, stcModify(uid, sid, 7, 0x86, 3, 0), 16, 3)
	ownerStatus(t, m, 0xa01, stcModify(uid, sid, 7, 0x81, 3, 1), 16, 3)
	other := steeringUID(t, m)
	ownerStatus(t, m, 0xa01, stcModify(other, sid, 7, 0x83, 3, 0), 16, 3)
	mustCommand(t, m, 0xa01, stcModify(uid, sid, 1, 0x83, 3, 0))
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, frame))
	postTX(t, m, mem, wireSQ, key, 0, frame)
	if len(link.tx) != 0 || m.cqs[2].producer != 1 {
		t.Fatal("DROP did not retire SEND")
	}
	d := steeringRequest(uid, 64)
	d[16] = 1
	binary.BigEndian.PutUint32(d[20:], target)
	assertDestroyReference(t, m, 0x931, d)
	revoke := make([]byte, 64)
	revoke[7], revoke[16] = 1, 1
	mustCommand(t, m, 0x92f, revoke)
	postTX(t, m, mem, wireSQ, key, 1, frame)
	if len(link.tx) != 1 || m.txRoot != 0 {
		t.Fatal("root revoke did not restore wire")
	}
	m.resetResources()
	if m.txRoot != 0 {
		t.Fatal("TX reset retained root")
	}
}
func TestHWSNICTransmitCounterRetry(t *testing.T) {
	m, mem, link, _, uar, sq, rtc, target, _, wireSQ, key := txFixture(t)
	counter := mustCommand(t, m, 0x939, make([]byte, 16))
	var group uint32
	for id := range m.tables[m.txRoot].groups {
		group = id
	}
	rule := append(entryJump(0, m.txRoot, group, target), make([]byte, 8)...)
	rule[16] = 1
	del := make([]byte, 64)
	del[16] = 1
	binary.BigEndian.PutUint32(del[20:], m.txRoot)
	mustCommand(t, m, 0x938, del)
	set(rule[64:], "flow_context", "action", 12)
	set(rule[64:], "flow_context", "flow_counter_list_size", 1)
	binary.BigEndian.PutUint32(rule[840:], counter)

	mustCommand(t, m, 0x936, rule)
	frame := ethernetFrame()
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, frame))
	link.blocked = true
	postTX(t, m, mem, wireSQ, key, 0, frame)
	if m.flowCounters[counter].packets != 0 {
		t.Fatal("counted blocked packet")
	}
	ringSend(t, m, wireSQ)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	link.blocked = false
	ringSend(t, m, wireSQ)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || m.flowCounters[counter].packets != 1 || m.flowCounters[counter].octets != uint64(len(frame)) {
		t.Fatal("retry counter not exactly once")
	}
}
func TestHWSNICTransmitMetadataIntoFDB(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, _, sid, wireSQ, key := txFixture(t)
	field := uint16(0x55)
	st := stcModify(uid, sid, 5, 6, 6, 0)
	binary.BigEndian.PutUint16(st[48:], 0x1000|field)
	mustCommand(t, m, 0xa01, st)
	frame := ethernetFrame()
	w := gtaWQE(sq, rtc, 0, false, frame)
	binary.BigEndian.PutUint32(w[20:], 3<<29)
	binary.BigEndian.PutUint32(w[32:], 5)
	clear(w[36:40])
	binary.BigEndian.PutUint32(w[92:], 0x12345678)
	userPostGTA(t, m, mem, uar, sq, w)
	in := make([]byte, 64)
	in[16] = 4
	fdb := mustCommand(t, m, 0x930, in)
	g := make([]byte, 1024)
	g[16], g[63] = 4, 8
	binary.BigEndian.PutUint32(g[20:], fdb)
	binary.BigEndian.PutUint32(g[64+220:], 0xffffffff)
	group := mustCommand(t, m, 0x933, g)
	rule := make([]byte, 840)
	rule[16] = 4
	binary.BigEndian.PutUint32(rule[20:], fdb)
	set(rule[64:], "flow_context", "group_id", uint64(group))
	set(rule[64:], "flow_context", "action", 4)
	set(rule[64:], "flow_context", "destination_list_size", 1)
	binary.BigEndian.PutUint32(section(rule[64:], "flow_context", "match_value")[220:], 0x12345678)
	binary.BigEndian.PutUint32(rule[832:], 0xffff)
	mustCommand(t, m, 0x936, rule)
	binary.BigEndian.PutUint32(in[20:], fdb)
	mustCommand(t, m, 0x92f, in)
	postTX(t, m, mem, wireSQ, key, 0, frame)
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("TX C4 lost on entry to FDB")
	}
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, true, frame))
	postTX(t, m, mem, wireSQ, key, 1, frame)
	if len(link.tx) != 1 {
		t.Fatal("FDB matched metadata from previous packet")
	}
}
func TestHWSNICTransmitTSODrop(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, _, sid, wireSQ, key := txFixture(t)
	mustCommand(t, m, 0xa01, stcModify(uid, sid, 1, 0x83, 3, 0))
	frame := make([]byte, 154)
	copy(frame[:14], ethernetFrame()[:14])
	binary.BigEndian.PutUint16(frame[12:], 0x800)
	frame[14], frame[23], frame[46] = 0x45, 6, 0x50
	binary.BigEndian.PutUint16(frame[16:], 140)
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, frame))
	copy(mem.data[0x80000:], frame)
	w := mem.data[0x70000:0x70040]
	w[3], w[11] = 0xe, 8
	binary.BigEndian.PutUint32(w[4:], wireSQ<<8|3)
	binary.BigEndian.PutUint16(w[22:], 40)
	binary.BigEndian.PutUint32(w[32:], uint32(len(frame)))
	binary.BigEndian.PutUint32(w[36:], key)
	binary.BigEndian.PutUint64(w[40:], 0x80000)
	binary.BigEndian.PutUint32(mem.data[0x33014:], 1)
	ringSend(t, m, wireSQ)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 0 || m.cqs[2].producer != 1 || mem.data[0x4203f] != 0 {
		t.Fatal("TSO bypassed TX DROP")
	}
}
func TestHWSNICTransmitHeaderReparse(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, target, sid, wireSQ, key := txFixture(t)
	original := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	ri := hwsRequest(uid, hwsRTC, 0, 144)
	copy(ri[16:], original.context[:])
	ri[32] |= 0x10
	rtc = mustCommand(t, m, 0xa00, ri)
	mustCommand(t, m, 0x93c, txBind(uid, target, rtc))
	next := txTable(t, m, uid, 2)
	def := hwsRequest(uid, hwsDefiner, 0, 144)
	def[35] = 61
	def[51] = 1
	binary.BigEndian.PutUint32(def[132:], 0xffff)
	did := mustCommand(t, m, 0xa00, def)
	binary.BigEndian.PutUint32(ri[44:], did)
	nrtc := mustCommand(t, m, 0xa00, ri)
	mustCommand(t, m, 0x93c, txBind(uid, next, nrtc))
	dropTable, dg := ownedTable(t, m, uid, 1, 3)
	drop := steeringRequest(uid, 832)
	drop[16] = 1
	binary.BigEndian.PutUint32(drop[20:], dropTable)
	set(drop[64:], "flow_context", "group_id", uint64(dg))
	set(drop[64:], "flow_context", "action", 2)
	mustCommand(t, m, 0x936, drop)
	miss := missModify(uid, next, 1, dropTable, 0, 0)
	miss[16] = 1
	mustCommand(t, m, 0x93c, miss)
	mustCommand(t, m, 0xa01, etherTypeSTC(uid, sid, 5, 0))
	mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x82, 3, next))
	frame := ethernetFrame()
	down := gtaWQE(sq, nrtc, 0, false, frame)
	clear(down[96:])
	binary.BigEndian.PutUint16(down[118:], 0x88b5)
	userPostGTA(t, m, mem, uar, sq, down)
	edit := gtaWQE(sq, rtc, 2, false, frame)
	binary.BigEndian.PutUint32(edit[20:], 3<<29)
	binary.BigEndian.PutUint32(edit[24:], 6)
	binary.BigEndian.PutUint32(edit[32:], 5)
	clear(edit[36:40])
	binary.BigEndian.PutUint32(edit[92:], 0x88b5)
	userPostGTA(t, m, mem, uar, sq, edit)
	postTX(t, m, mem, wireSQ, key, 0, frame)
	want := bytes.Clone(frame)
	binary.BigEndian.PutUint16(want[12:], 0x88b5)
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], want) || binary.BigEndian.Uint16(frame[12:]) != 0x806 {
		t.Fatal("TX static reparse/header edit failed")
	}
}
func TestHWSNICTransmitCarrierDropAndAllow(t *testing.T) {
	for _, drop := range []bool{false, true} {
		t.Run(fmt.Sprintf("drop%v", drop), func(t *testing.T) {
			m, mem, link, uid, uar, sq, rtc, target, sid, wireSQ, key := txFixture(t)
			counter := mustCommand(t, m, 0x939, make([]byte, 16))
			var group uint32
			for id := range m.tables[m.txRoot].groups {
				group = id
			}
			del := make([]byte, 64)
			del[16] = 1
			binary.BigEndian.PutUint32(del[20:], m.txRoot)
			mustCommand(t, m, 0x938, del)
			rule := append(entryJump(0, m.txRoot, group, target), make([]byte, 8)...)
			rule[16] = 1
			set(rule[64:], "flow_context", "action", 12)
			set(rule[64:], "flow_context", "flow_counter_list_size", 1)
			binary.BigEndian.PutUint32(rule[840:], counter)
			mustCommand(t, m, 0x936, rule)
			if drop {
				mustCommand(t, m, 0xa01, stcModify(uid, sid, 1, 0x83, 3, 0))
			}
			frame := ethernetFrame()
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, frame))
			m.port.admin = 0
			postTX(t, m, mem, wireSQ, key, 0, frame)
			if len(link.tx) != 0 {
				t.Fatal("transmitted without carrier")
			}
			if drop {
				if m.cqs[2].producer != 1 || m.objects[resourceKey{0x904, wireSQ}].consumer != 1 || m.flowCounters[counter].packets != 1 {
					t.Fatal("carrier blocked TX DROP completion/accounting")
				}
			} else {
				if m.cqs[2].producer != 0 || m.objects[resourceKey{0x904, wireSQ}].consumer != 0 || m.flowCounters[counter].packets != 0 {
					t.Fatal("carrier-down ALLOW retired")
				}
				// Changing the root while waiting must not reevaluate the held packet.
				revoke := make([]byte, 64)
				revoke[7], revoke[16] = 1, 1
				mustCommand(t, m, 0x92f, revoke)
				m.port.admin = 1
				ringSend(t, m, wireSQ)
				if err := m.HandleEvents(); err != nil {
					t.Fatal(err)
				}
				if len(link.tx) != 1 || m.cqs[2].producer != 1 || m.flowCounters[counter].packets != 1 {
					t.Fatal("carrier recovery lost held packet")
				}
			}
		})
	}
}
