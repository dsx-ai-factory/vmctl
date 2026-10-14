// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func hairpinCreate(uid uint16, kind uint16, data, packets byte, umem bool) []byte {
	in := steeringRequest(uid, 272)
	layout := "sqc"
	if kind == 0x908 {
		layout = "rqc"
	}
	set(in[32:], layout, "hairpin", 1)
	set(in[80:], "wq", "log_hairpin_data_sz", uint64(data))
	set(in[80:], "wq", "log_hairpin_num_packets", uint64(packets))
	if umem {
		set(in[80:], "wq", "dbr_umem_valid", 1)
		set(in[80:], "wq", "wq_umem_valid", 1)
	}
	return in
}
func hairpinTransition(m *Model, uid uint16, kind uint16, id uint32, old, next byte, peer uint32) []byte {
	in := steeringRequest(uid, 272)
	binary.BigEndian.PutUint32(in[8:], id)
	in[8] |= old << 4
	layout, name := "sqc", "hairpin_peer_rq"
	if kind == 0x908 {
		layout, name = "rqc", "hairpin_peer_sq"
	}
	set(in[32:], layout, "state", uint64(next))
	if next == 1 {
		set(in[32:], layout, name, uint64(peer))
		set(in[32:], layout, "hairpin_peer_vhca", get(m.caps[:], "cmd_hca_cap", "vhca_id"))
	}
	return in
}
func makeHairpinPair(t *testing.T, m *Model, uid uint16, data, packets byte) (uint32, uint32) {
	t.Helper()
	sq := mustCommand(t, m, 0x904, hairpinCreate(uid, 0x904, data, packets, true))
	rq := mustCommand(t, m, 0x908, hairpinCreate(uid, 0x908, data, packets, true))
	mustCommand(t, m, 0x905, hairpinTransition(m, uid, 0x904, sq, 0, 1, rq))
	mustCommand(t, m, 0x909, hairpinTransition(m, uid, 0x908, rq, 0, 1, sq))
	return sq, rq
}
func TestHairpinQueuedHWSReceiveToWireNoDMA(t *testing.T) {
	m, mem, link, uid, uar, programSQ, rtc, stc, target, root, group := ownedNICGraph(t)
	sq, rq := makeHairpinPair(t, m, uid, 16, 10)
	ti := steeringRequest(uid, 272)
	set(ti[32:], "tirc", "inline_rqn", uint64(rq))
	tir := mustCommand(t, m, 0x900, ti)
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x81, 3, tir))
	copySTC := stcModify(uid, stc, 5, 5, 6, 0)
	copy(copySTC[48:], []byte{0x30, 0x52, 0, 0, 0, 0x50, 0, 0})
	mustCommand(t, m, 0xa01, copySTC)
	w := gtaWQE(programSQ, rtc, 0, false, ethernetFrame())
	binary.BigEndian.PutUint32(w[20:], 3<<29)
	binary.BigEndian.PutUint32(w[32:], 5)
	clear(w[36:40])
	userPostGTA(t, m, mem, uar, programSQ, w)
	mh := metadataAlloc(0, 0, 0xfedcba98)
	mh[12] = 0
	binary.BigEndian.PutUint16(mh[16:], 0x1052)
	hid := mustCommand(t, m, 0x940, mh)
	jump := nicEntryJump(0, root, group, target)
	set(jump[64:], "flow_context", "action", 0x44)
	set(jump[64:], "flow_context", "modify_header_id", uint64(hid))
	mustCommand(t, m, 0x936, jump)
	// RX produces a queued internal packet. Inspect its metadata before the
	// normal event dispatcher executes TX; no guest buffers or CQ are touched.
	rqn, tag, b, frame, match, lookupErr := m.steerPacket(packetMatch(ethernetFrame()), ethernetFrame(), 0)
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	if rqn != rq {
		t.Fatal("HWS did not select hairpin RQ")
	}
	if _, err := m.dispatchReceive(m.objects[resourceKey{0x908, rq}], frame, tag, b, match, 0); err != nil {
		t.Fatal(err)
	}
	queued := m.objects[resourceKey{0x904, sq}].hairpinPackets
	if len(queued) != 1 || queued[0].registerB != 0xfedcba98 || binary.BigEndian.Uint32(queued[0].match[232:]) != 0xfedcba98 {
		t.Fatal("RX metadata lost")
	}
	writes, producer := len(mem.writes), m.cqs[1].producer
	mem.failRead, mem.failWrite = 0, 0
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], ethernetFrame()) || len(mem.writes) != writes || m.cqs[1].producer != producer {
		t.Fatal("hairpin did not forward without DMA/CQ")
	}
	// Exercise the entire link ingress→queued HWS→paired TX path too.
	link.rx = append(link.rx, ethernetFrame())
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 2 || len(mem.writes) != writes {
		t.Fatal("real ingress hairpin failed")
	}
	// Hairpin SQ doorbells cannot turn it into a host DMA send queue.
	m.ringSQ(0, sq)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 2 {
		t.Fatal("hairpin SQ processed host doorbell")
	}
	// Real TX metadata edit must be visible to FDB matching on the paired SQN.
	tx, txg := ownedTable(t, m, 0, 1, 0)
	edit := metadataAlloc(0, 0, 0x12345678)
	edit[12] = 1
	binary.BigEndian.PutUint16(edit[16:], 0x1053)
	eid := mustCommand(t, m, 0x940, edit)
	txrule := steeringRequest(0, 832)
	txrule[16] = 1
	binary.BigEndian.PutUint32(txrule[20:], tx)
	set(txrule[64:], "flow_context", "group_id", uint64(txg))
	set(txrule[64:], "flow_context", "action", 0x41)
	set(txrule[64:], "flow_context", "modify_header_id", uint64(eid))
	mustCommand(t, m, 0x936, txrule)
	txroot := make([]byte, 64)
	txroot[16] = 1
	binary.BigEndian.PutUint32(txroot[20:], tx)
	mustCommand(t, m, 0x92f, txroot)
	ft := make([]byte, 64)
	ft[16] = 4
	fdb := mustCommand(t, m, 0x930, ft)
	fg := make([]byte, 1024)
	fg[16], fg[63] = 4, 10
	binary.BigEndian.PutUint32(fg[20:], fdb)
	binary.BigEndian.PutUint32(fg[64+228:], 0xffffffff)
	set(fg[64+64:], "fte_match_set_misc", "source_sqn", 0xffffff)
	fid := mustCommand(t, m, 0x933, fg)
	rule := steeringRequest(0, 840)
	rule[16] = 4
	binary.BigEndian.PutUint32(rule[20:], fdb)
	set(rule[64:], "flow_context", "group_id", uint64(fid))
	set(rule[64:], "flow_context", "action", 4)
	set(rule[64:], "flow_context", "destination_list_size", 1)
	binary.BigEndian.PutUint32(rule[832:], 0xffff)
	value := section(rule[64:], "flow_context", "match_value")
	binary.BigEndian.PutUint32(value[228:], 0x12345678)
	set(value[64:], "fte_match_set_misc", "source_sqn", uint64(sq))
	mustCommand(t, m, 0x936, rule)
	gtaRoot(t, m, fdb)
	if _, err := m.dispatchReceive(m.objects[resourceKey{0x908, rq}], frame, tag, b, match, 0); err != nil {
		t.Fatal(err)
	}
	if !m.processHairpin(sq, m.objects[resourceKey{0x904, sq}]) {
		t.Fatal("hairpin TX made no progress")
	}
	pending := m.pendingSwitchPackets()
	if len(pending) != 1 || pending[0].registerB != 0xfedcba98 || pending[0].sqn != sq || binary.BigEndian.Uint32(pending[0].queuedMetadata[20:]) != 0x12345678 {
		t.Fatal("TX/FDB metadata handoff wrong")
	}
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 3 {
		t.Fatal("TX edited metadata did not match FDB")
	}
	binary.BigEndian.PutUint16(txroot[6:], 1)
	clear(txroot[20:24])
	mustCommand(t, m, 0x92f, txroot)
	if _, err := m.dispatchReceive(m.objects[resourceKey{0x908, rq}], frame, tag, b, match, 0); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 3 {
		t.Fatal("FDB matched without required TX edit")
	}
	// Deliberate manager->hairpin->FDB loop must terminate without recursion.
	loop, lg := ownedTable(t, m, 0, 4, 0)
	lr := entryJump(0, loop, lg, uint32(m.managerVport()))
	binary.BigEndian.PutUint32(lr[832:], uint32(m.managerVport()))
	mustCommand(t, m, 0x936, lr)
	gtaRoot(t, m, loop)
	link.rx = append(link.rx, ethernetFrame())
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.switchDepth != 0 || len(m.objects[resourceKey{0x904, sq}].hairpinPackets) != 0 || len(link.tx) != 3 {
		t.Fatal("hairpin loop did not terminate at hop bound")
	}
}
func TestHairpinPeerOwnershipLifecycleAndMalformed(t *testing.T) {
	m, _ := sfManager(t)
	uid, other := steeringUID(t, m), steeringUID(t, m)
	sq := mustCommand(t, m, 0x904, hairpinCreate(uid, 0x904, 16, 10, false))
	rq := mustCommand(t, m, 0x908, hairpinCreate(uid, 0x908, 16, 10, true))
	foreign := mustCommand(t, m, 0x908, hairpinCreate(other, 0x908, 16, 10, false))
	ownerStatus(t, m, 0x905, hairpinTransition(m, uid, 0x904, sq, 0, 1, foreign), 16, 3)
	bad := hairpinTransition(m, uid, 0x904, sq, 0, 1, rq)
	set(bad[32:], "sqc", "hairpin_peer_vhca", 0xffff)
	ownerStatus(t, m, 0x905, bad, 16, 3)
	mustCommand(t, m, 0x905, hairpinTransition(m, uid, 0x904, sq, 0, 1, rq))
	if _, peer := m.hairpinPeer(m.objects[resourceKey{0x908, rq}]); peer != nil {
		t.Fatal("one-sided pair became active")
	}
	mustCommand(t, m, 0x909, hairpinTransition(m, uid, 0x908, rq, 0, 1, sq))
	// A second RQ cannot bind an already-ready SQ whose reciprocal RQ differs.
	if _, err := m.dispatchReceive(m.objects[resourceKey{0x908, rq}], ethernetFrame(), 0, 0, packetMatch(ethernetFrame()), 0); err != nil {
		t.Fatal(err)
	}
	anotherRQ := mustCommand(t, m, 0x908, hairpinCreate(uid, 0x908, 16, 10, false))
	ownerStatus(t, m, 0x909, hairpinTransition(m, uid, 0x908, anotherRQ, 0, 1, sq), 16, 3)
	if len(m.objects[resourceKey{0x904, sq}].hairpinPackets) != 1 || get(m.objects[resourceKey{0x908, anotherRQ}].context, "rqc", "state") != 0 {
		t.Fatal("failed contradictory binding changed pair/queue")
	}
	mustCommand(t, m, 0x90a, resourceIn(uid, anotherRQ))
	assertIncomingReference(t, m, resourceKey{0x904, sq})
	assertIncomingReference(t, m, resourceKey{0x908, rq})
	ownerStatus(t, m, 0x905, hairpinTransition(m, other, 0x904, sq, 1, 0, 0), 16, 5)
	mustCommand(t, m, 0x905, hairpinTransition(m, uid, 0x904, sq, 1, 0, 0))
	replacementRQ := mustCommand(t, m, 0x908, hairpinCreate(uid, 0x908, 16, 10, false))
	ownerStatus(t, m, 0x905, hairpinTransition(m, uid, 0x904, sq, 0, 1, replacementRQ), 16, 6)
	if get(m.objects[resourceKey{0x904, sq}].context, "sqc", "state") != 0 {
		t.Fatal("partial reset allowed conflicting rebind")
	}
	mustCommand(t, m, 0x909, hairpinTransition(m, uid, 0x908, rq, 1, 0, 0))
	mustCommand(t, m, 0x90a, resourceIn(uid, replacementRQ))
	mustCommand(t, m, 0x906, resourceIn(uid, sq))
	mustCommand(t, m, 0x90a, resourceIn(uid, rq))
	ownerStatus(t, m, 0x907, resourceIn(uid, sq), 272, 5)
	for _, patch := range []struct {
		at int
		v  byte
	}{{116, 0xda}, {117, 17}, {116, 0x40}, {112, 1}, {120, 1}, {88, 1}, {40, 1}} {
		in := hairpinCreate(uid, 0x904, 16, 10, false)
		in[patch.at] = patch.v
		ownerStatus(t, m, 0x904, in, 16, 3)
	}
}
func resourceIn(uid uint16, id uint32) []byte {
	in := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(in[8:], id)
	return in
}

func TestHairpinQueueBoundsResetAndCapabilities(t *testing.T) {
	for _, packets := range []byte{0, 10} {
		t.Run(string(rune('a'+packets)), func(t *testing.T) {
			m, _ := sfManager(t)
			uid := steeringUID(t, m)
			sq, rq := makeHairpinPair(t, m, uid, 10, packets)
			frame := make([]byte, 700)
			copy(frame, ethernetFrame())
			r := m.objects[resourceKey{0x908, rq}]
			s := m.objects[resourceKey{0x904, sq}]
			for range 2 {
				if _, err := m.dispatchReceive(r, frame, 0, 0, packetMatch(frame), 0); err != nil {
					t.Fatal(err)
				}
			}
			if len(s.hairpinPackets) != 1 || s.hairpinBytes != 700 {
				t.Fatal("packet or byte budget exceeded")
			}
			mustCommand(t, m, 0x905, hairpinTransition(m, uid, 0x904, sq, 1, 0, 0))
			if len(s.hairpinPackets) != 0 || s.hairpinBytes != 0 {
				t.Fatal("reset leaked device storage")
			}
			for _, w := range m.dispatchOwner().ready {
				if w.kind == workHairpin {
					t.Fatal("reset retained runnable work")
				}
			}
		})
	}
	m, _ := sfManager(t)
	uid, other := steeringUID(t, m), steeringUID(t, m)
	for _, kind := range []uint16{0x904, 0x908} {
		for range 64 {
			mustCommand(t, m, kind, hairpinCreate(uid, kind, 16, 10, true))
		}
		ownerStatus(t, m, kind, hairpinCreate(other, kind, 16, 10, true), 16, 0xf)
	}
	for _, mode := range []uint16{0, 1} {
		q := make([]byte, 16)
		binary.BigEndian.PutUint16(q[6:], mode)
		out := firmware(t, m, 0x100, q, 4112)
		for name, want := range map[string]uint64{"hairpin": 1, "log_max_hairpin_queues": 6, "log_max_hairpin_wq_data_sz": 16, "log_max_hairpin_num_packets": 10, "log_min_hairpin_wq_data_sz": 10} {
			if get(out[16:], "cmd_hca_cap", name) != want {
				t.Fatalf("cap%s", name)
			}
		}
	}
	m.resetResources()
	if len(m.objects) != 0 || len(m.ready) != 0 {
		t.Fatal("reset leaked hairpin objects/work")
	}
}
func TestHairpinResetPurgesFDBPendingAndTISPins(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	td := mustCommand(t, m, 0x816, steeringRequest(uid, 16))
	tisIn := steeringRequest(uid, 192)
	set(tisIn[32:], "tisc", "transport_domain", uint64(td))
	tis := mustCommand(t, m, 0x912, tisIn)
	in := hairpinCreate(uid, 0x904, 16, 10, true)
	set(in[32:], "sqc", "tis_lst_sz", 1)
	set(in[32:], "sqc", "tis_num_0", uint64(tis))
	sq := mustCommand(t, m, 0x904, in)
	rq := mustCommand(t, m, 0x908, hairpinCreate(uid, 0x908, 16, 10, true))
	mustCommand(t, m, 0x905, hairpinTransition(m, uid, 0x904, sq, 0, 1, rq))
	mustCommand(t, m, 0x909, hairpinTransition(m, uid, 0x908, rq, 0, 1, sq))
	ownerStatus(t, m, 0x914, resourceIn(uid, tis), 16, 6)
	if !m.enqueueSwitchPacket(switchPacket{source: m.managerVport(), sqn: sq, frame: ethernetFrame(), hairpinHops: 1}) {
		t.Fatal("enqueue failed")
	}
	mustCommand(t, m, 0x909, hairpinTransition(m, uid, 0x908, rq, 1, 0, 0))
	if m.switchDepth != 0 || len(m.pendingSwitchPackets()) != 0 {
		t.Fatal("RQ reset retained paired SQ frames in FDB")
	}
	mustCommand(t, m, 0x905, hairpinTransition(m, uid, 0x904, sq, 1, 0, 0))
	mustCommand(t, m, 0x906, resourceIn(uid, sq))
	mustCommand(t, m, 0x90a, resourceIn(uid, rq))
	mustCommand(t, m, 0x914, resourceIn(uid, tis))
}
