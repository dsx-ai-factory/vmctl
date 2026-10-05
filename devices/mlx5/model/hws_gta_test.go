// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func gtaFixture(t *testing.T) (*Model, *memory, *testLink, uint32, uint32, uint32) {
	t.Helper()
	m, mem := sfManager(t)
	eq := createTestEQ(t, m)
	rtc := rtcRequest(t, m, 0, 0xb)
	def := hwsRequest(0, hwsDefiner, 0, 144)
	def[35] = 61
	def[50] = 1 // DW1 selects header DW1.
	for _, at := range []int{128, 129, 132, 133, 134, 135} {
		def[at] = 0xff
	} // context mask offsets28,29,32..35.
	defID := mustCommand(t, m, 0xa00, def)
	binary.BigEndian.PutUint32(rtc[44:], defID)
	stc := hwsRequest(0, hwsSTC, 0, 144)
	stc[12], stc[33] = 3, 0xb
	stcID := mustCommand(t, m, 0xa00, stc)
	binary.BigEndian.PutUint32(rtc[48:], stcID)
	for i, pos := range []byte{0, 3, 5, 6, 7} {
		action := byte(0)
		if i == 1 {
			action = 0x86
		}
		mustCommand(t, m, 0xa01, stcModify(0, stcID, uint32(i), action, pos, 0))
	}
	rtcID := mustCommand(t, m, 0xa00, rtc)
	cq := make([]byte, 280)
	for k, v := range map[string]uint64{"log_cq_size": 2, "uar_page": 2, "c_eqn_or_apu_element": uint64(eq), "dbr_addr": 0x30000} {
		set(cq[16:80], "cqc", k, v)
	}
	binary.BigEndian.PutUint64(cq[272:], 0x40000)
	cqn := mustCommand(t, m, 0x400, cq)
	sq := make([]byte, 280)
	sq[32], sq[33] = 0x10, 1
	set(sq[32:], "sqc", "cqn", uint64(cqn))
	for k, v := range map[string]uint64{"pd": uint64(binary.BigEndian.Uint32(rtc[32:36])), "uar_page": 2, "wq_type": 1, "log_wq_stride": 6, "log_wq_sz": 2, "dbr_addr": 0x31000} {
		set(sq[80:], "wq", k, v)
	}
	binary.BigEndian.PutUint64(sq[272:], 0x50000)
	sqn := mustCommand(t, m, 0x904, sq)
	ready := make([]byte, 272)
	binary.BigEndian.PutUint32(ready[8:], sqn)
	set(ready[32:], "sqc", "state", 1)
	mustCommand(t, m, 0x905, ready)
	table := graphTable(t, m, 0, 0, true)
	mustCommand(t, m, 0x93c, rtcBind(0, table, 0, rtcID))
	link := &testLink{}
	m.SetPacketLink(link)
	return m, mem, link, sqn, rtcID, table
}
func gtaWQE(sqn, rtc uint32, index uint16, remove bool, frame []byte) []byte {
	w := make([]byte, 128)
	w[3] = 0x2c
	binary.BigEndian.PutUint16(w[1:], index)
	binary.BigEndian.PutUint32(w[4:], sqn<<8|8)
	w[11] = 8
	binary.BigEndian.PutUint32(w[12:], rtc)
	if remove {
		w[16] = 0x10
	} else {
		binary.BigEndian.PutUint32(w[20:], 4<<29)
		for i := 1; i < 5; i++ {
			binary.BigEndian.PutUint32(w[20+i*4:], uint32(i))
		}
	}
	copy(w[112:114], frame[4:6])
	copy(w[116:120], frame[:4])
	return w
}
func postGTA(t *testing.T, m *Model, mem *memory, sqn uint32, w []byte) {
	t.Helper()
	index := binary.BigEndian.Uint16(w[1:3])
	for i, b := range w {
		mem.data[0x50000+(int(index)*64+i)%256] = b
	}
	binary.BigEndian.PutUint32(mem.data[0x31004:], uint32(index+2))
	ringOwnedSQ(t, m, 2, sqn)
}
func TestHWSSteeringWQEChangesRealPacketForwarding(t *testing.T) {
	m, mem, link, sqn, rtc, table := gtaFixture(t)
	frame := ethernetFrame()
	postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 0, false, frame))
	if mem.data[0x4003f] != 0 || binary.BigEndian.Uint32(mem.data[0x40038:])>>24 != 0x2c {
		t.Fatal("GTA activation CQE failed")
	}
	root := make([]byte, 64)
	root[16] = 4
	binary.BigEndian.PutUint32(root[20:], table)
	mustCommand(t, m, 0x92f, root)
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("activated rule did not forward unchanged frame")
	}
	miss := append([]byte(nil), frame...)
	miss[0] ^= 1
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: miss}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("MAC miss forwarded")
	}
	postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 2, true, frame))
	if mem.data[0x4007f] != 0 {
		t.Fatal("GTA deletion failed")
	}
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("deleted rule forwarded")
	}
}

func resetGTAQueue(t *testing.T, m *Model, sqn uint32) {
	t.Helper()
	sq := m.objects[resourceKey{0x904, sqn}]
	in := steeringRequest(sq.owner, 272)
	binary.BigEndian.PutUint32(in[8:], sqn)
	in[8] |= byte(get(sq.context, "sqc", "state")) << 4
	mustCommand(t, m, 0x905, in)
	in[8] = 0
	set(in[32:], "sqc", "state", 1)
	mustCommand(t, m, 0x905, in)
}
func gtaRoot(t *testing.T, m *Model, table uint32) {
	t.Helper()
	in := steeringRequest(0, 64)
	in[16] = 4
	binary.BigEndian.PutUint32(in[20:], table)
	mustCommand(t, m, 0x92f, in)
}
func TestHWSSteeringMalformedActivationIsAtomic(t *testing.T) {
	for _, at := range []int{0, 2, 4, 7, 8, 11, 12, 16, 19, 20, 24, 28, 32, 36, 40, 63, 64, 95} {
		t.Run(string(rune('a'+at)), func(t *testing.T) {
			m, mem, _, sqn, rtc, _ := gtaFixture(t)
			w := gtaWQE(sqn, rtc, 0, false, ethernetFrame())
			w[at] ^= 0x80
			copy(mem.data[0x50000:], w)
			binary.BigEndian.PutUint32(mem.data[0x31004:], 2)
			ringOwnedSQ(t, m, 2, sqn)
			if mem.data[0x4003f] != 0xd0 || len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 0 {
				t.Fatal("malformed activation changed rules or succeeded")
			}
			resetGTAQueue(t, m, sqn)
			postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 0, false, ethernetFrame()))
			if mem.data[0x4007f] != 0 || len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 1 {
				t.Fatal("valid request did not recover")
			}
		})
	}
}
func TestHWSSteeringCompletionFailureIsAtomic(t *testing.T) {
	m, mem, _, sqn, rtc, _ := gtaFixture(t)
	w := gtaWQE(sqn, rtc, 0, false, ethernetFrame())
	copy(mem.data[0x50000:], w)
	binary.BigEndian.PutUint32(mem.data[0x31004:], 2)
	mem.failWrite = 0x4003f
	var db [8]byte
	binary.BigEndian.PutUint32(db[4:], sqn<<8|1)
	if err := m.Write(2<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleEvents(); err == nil {
		t.Fatal("hidden CQ DMA failure")
	}
	sq := m.objects[resourceKey{0x904, sqn}]
	if sq.consumer != 0 || len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 0 {
		t.Fatal("unpublished completion committed activation")
	}
	mem.failWrite = ^uint64(0)
	resetGTAQueue(t, m, sqn)
	ringOwnedSQ(t, m, 2, sqn)
	if sq.consumer != 2 || len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 1 {
		t.Fatal("failed completion could not retry")
	}
}
func TestHWSSteeringDropReplacementAndLifetime(t *testing.T) {
	m, mem, link, sqn, rtc, table := gtaFixture(t)
	leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	stc := binary.BigEndian.Uint32(leaf.context[32:36])
	mustCommand(t, m, 0xa01, stcModify(0, stc, 5, 0x83, 3, 0))
	frame := ethernetFrame()
	gtaRoot(t, m, table)
	postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 0, false, frame))
	ownerStatus(t, m, 0xa01, stcModify(0, stc, 1, 0x83, 3, 0), 16, 6)
	drop := gtaWQE(sqn, rtc, 2, false, frame)
	binary.BigEndian.PutUint32(drop[24:], 5)
	postGTA(t, m, mem, sqn, drop)
	if len(leaf.entries) != 1 {
		t.Fatal("replacement leaked a slot")
	}
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 0 {
		t.Fatal("DROP forwarded")
	}
	// Replaced slots release their action references; live DROP remains pinned.
	mustCommand(t, m, 0xa01, stcModify(0, stc, 1, 0x83, 3, 0))
	ownerStatus(t, m, 0xa01, stcModify(0, stc, 5, 0x86, 3, 0), 16, 6)
	assertDestroyReference(t, m, 0xa03, hwsRequest(0, hwsRTC, rtc, 16))
	mustCommand(t, m, 0x93c, rtcBind(0, table, 0, 0))
	postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 4, true, frame))
	mustCommand(t, m, 0xa01, stcModify(0, stc, 5, 0x86, 3, 0))
	ownerStatus(t, m, 0xa03, hwsRequest(0, hwsRTC, rtc, 16), 16, 0)
	// A stale RTC must produce an error without resurrecting storage.
	postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 6, false, frame))
	if mem.data[0x400ff] != 0xd0 {
		t.Fatal("stale RTC accepted")
	}
}
func TestHWSSteeringCQBackpressureAndSharedCapacity(t *testing.T) {
	m, mem, _, sqn, rtc, _ := gtaFixture(t)
	leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	other := hwsRequest(0, hwsRTC, 0, 144)
	copy(other[16:], leaf.context[:])
	otherID := mustCommand(t, m, 0xa00, other)
	for i := 0; i < 4; i++ {
		f := ethernetFrame()
		f[0] = byte(i)
		postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, uint16(2*i), false, f))
	}
	if len(leaf.entries) != 4 {
		t.Fatal("STE range did not fill")
	}
	f := ethernetFrame()
	f[0] = 9
	postGTA(t, m, mem, sqn, gtaWQE(sqn, otherID, 8, false, f))
	if m.objects[resourceKey{0x904, sqn}].consumer != 8 {
		t.Fatal("full CQ consumed WQE")
	}
	binary.BigEndian.PutUint32(mem.data[0x30000:], 4)
	ringOwnedSQ(t, m, 2, sqn)
	if mem.data[0x4003f] != 0xd1 || len(m.hwsLeaves[resourceKey{hwsRTC, otherID}].entries) != 0 {
		t.Fatal("overlapping RTC overcommitted shared STE storage")
	}
	resetGTAQueue(t, m, sqn)
	f[0] = 0
	postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 0, true, f))
	f[0] = 9
	postGTA(t, m, mem, sqn, gtaWQE(sqn, otherID, 2, false, f))
	if len(m.hwsLeaves[resourceKey{hwsRTC, otherID}].entries) != 1 {
		t.Fatal("deletion did not release shared capacity")
	}
	m.resetResources()
	if len(m.hwsLeaves) != 0 || len(m.objects) != 0 {
		t.Fatal("reset retained steering state")
	}
}

func TestHWSSteeringDevXUIDAndPDIsolation(t *testing.T) {
	m, mem, uid, uar, cqn, sqn, _ := devxQueueFixture(t)
	in := rtcRequest(t, m, uid, 0xb)
	binary.BigEndian.PutUint32(in[32:], get32(m.objects[resourceKey{0x904, sqn}].context[48:], "wq", "pd"))
	stc := hwsRequest(uid, hwsSTC, 0, 144)
	stc[12], stc[33] = 3, 0xb
	stcID := mustCommand(t, m, 0xa00, stc)
	binary.BigEndian.PutUint32(in[48:], stcID)
	for i, pos := range []byte{0, 3, 5, 6, 7} {
		action := byte(0)
		if i == 1 {
			action = 0x83
		}
		mustCommand(t, m, 0xa01, stcModify(uid, stcID, uint32(i), action, pos, 0))
	}
	rtc := mustCommand(t, m, 0xa00, in)
	post := func(id uint32) {
		copy(mem.data[0x50000:], gtaWQE(sqn, id, 0, false, ethernetFrame()))
		binary.BigEndian.PutUint32(mem.data[0x31004:], 2)
		ringOwnedSQ(t, m, uar, sqn)
	}
	post(rtc)
	if m.cqs[cqn].producer != 1 || len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 1 {
		t.Fatal("UID-owned UMEM SQ did not program its RTC")
	}
	table := graphTable(t, m, uid, 0, true)
	mustCommand(t, m, 0x93c, rtcBind(uid, table, 0, rtc))
	root := steeringRequest(uid, 64)
	root[16] = 4
	binary.BigEndian.PutUint32(root[20:], table)
	ownerStatus(t, m, 0x92f, root, 16, 2)
	binary.BigEndian.PutUint16(root[2:], 0)
	ownerStatus(t, m, 0x92f, root, 16, 3)
	if m.fdbRoot != 0 {
		t.Fatal("userspace graph seized switch root")
	}
	foreign := mustCommand(t, m, 0xa00, rtcRequest(t, m, steeringUID(t, m), 0xb))
	badPD := mustCommand(t, m, 0xa00, rtcRequest(t, m, uid, 0xb))
	for _, id := range []uint32{foreign, badPD, 0xffffff} {
		resetGTAQueue(t, m, sqn)
		post(id)
		if get(m.objects[resourceKey{0x904, sqn}].context, "sqc", "state") != 3 || len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 1 {
			t.Fatal("foreign/stale RTC or wrong PD accepted")
		}
	}
}
func TestHWSSteeringUnsignaledOrderingAndRingWrap(t *testing.T) {
	m, mem, link, sqn, rtc, table := gtaFixture(t)
	gtaRoot(t, m, table)
	frame := ethernetFrame()
	// NOP shifts the 128-byte WQE so its two blocks cross the ring boundary.
	binary.BigEndian.PutUint32(mem.data[0x50004:], sqn<<8|1)
	binary.BigEndian.PutUint32(mem.data[0x31004:], 1)
	ringOwnedSQ(t, m, 2, sqn)
	w := gtaWQE(sqn, rtc, 1, false, frame)
	w[11] = 0
	postGTA(t, m, mem, sqn, w)
	postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 3, true, frame))
	if binary.BigEndian.Uint16(mem.data[0x4003c:]) != 3 {
		t.Fatal("CQE did not order prior unsignaled activation")
	}
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 0 {
		t.Fatal("wrapped deletion left rule active")
	}
	postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 5, false, frame))
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("queue did not recover after wrap")
	}
}
func TestHWSSelectDefinerSupportedFieldsAndUnknownRejection(t *testing.T) {
	// A byte selector reads parsed outer EtherType, not a fixed frame offset.
	m, mem, _, sqn, rtc, _ := gtaFixture(t)
	leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	in := hwsRequest(0, hwsDefiner, 0, 144)
	in[35] = 61
	in[16+51] = 6
	in[16+50] = 7
	in[16+127] = 0xff
	in[16+126] = 0xff
	def := mustCommand(t, m, 0xa00, in)
	ctx := hwsRequest(0, hwsRTC, 0, 144)
	copy(ctx[16:], leaf.context[:])
	binary.BigEndian.PutUint32(ctx[44:], def)
	id := mustCommand(t, m, 0xa00, ctx)
	frame := ethernetFrame()
	w := gtaWQE(sqn, id, 0, false, frame)
	clear(w[96:])
	w[127], w[126] = frame[12], frame[13]
	postGTA(t, m, mem, sqn, w)
	ft := &flowTable{kind: 4, rtcs: [2]uint32{0, id}}
	if hit, _, selectorErr := m.rtcMatch(ft, switchMatch(switchPacket{source: 0, frame: frame})); selectorErr != nil || hit == nil {
		t.Fatal("EtherType byte-selector miss")
	}
	// Unknown parser bytes with a significant mask are rejected at activation.
	in[16+51] = 200
	unknown := mustCommand(t, m, 0xa00, in)
	binary.BigEndian.PutUint32(ctx[44:], unknown)
	unknownRTC := mustCommand(t, m, 0xa00, ctx)
	postGTA(t, m, mem, sqn, gtaWQE(sqn, unknownRTC, 2, false, frame))
	if mem.data[0x4007f] != 0xd0 {
		t.Fatal("unknown parser field accepted")
	}
}

func TestHWSSteeringPublishedCQENotReplayedOnEQFailure(t *testing.T) {
	m, mem, _, sqn, rtc, _ := gtaFixture(t)
	sq := m.objects[resourceKey{0x904, sqn}]
	cqn := get32(sq.context, "sqc", "cqn")
	var arm [8]byte
	binary.BigEndian.PutUint32(arm[4:], cqn)
	if err := m.armCQ(2, arm); err != nil {
		t.Fatal(err)
	}
	copy(mem.data[0x50000:], gtaWQE(sqn, rtc, 0, false, ethernetFrame()))
	binary.BigEndian.PutUint32(mem.data[0x31004:], 2)
	mem.failWrite = 0x20000
	var db [8]byte
	binary.BigEndian.PutUint32(db[4:], sqn<<8|1)
	if err := m.Write(2<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleEvents(); err == nil {
		t.Fatal("EQ failure hidden")
	}
	if sq.consumer != 2 || m.cqs[cqn].producer != 1 || len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 1 {
		t.Fatal("published WQE did not commit exactly once")
	}
}
func TestHWSSteeringLocalHostVportAndDirection(t *testing.T) {
	m, mem, _, sqn, rtc, table := gtaFixture(t)
	m.enabled = false
	hp := &hostFunctionPeers{id: "h", role: "host", connected: true, capacity: 128}
	dp := &hostFunctionPeers{id: "d", role: "dpu", connected: true, capacity: 128}
	hp.remote, dp.remote = dp, hp
	m.ConfigureHostFunctions(dp, true, true, MaxVFs, [6]byte{2, 1, 2, 3, 4, 0})
	m.enabled = true
	m.hostFunctions.count, m.hostFunctions.desired = 1, 1
	link := &testLink{}
	m.SetHostFunctionLink(1, link)
	m.hostFunctions.ports[1].enabled = true
	leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	stc := binary.BigEndian.Uint32(leaf.context[32:36])
	action := stcVport(0, stc, 0x85, 0, 1, false)
	binary.BigEndian.PutUint32(action[12:], 1)
	mustCommand(t, m, 0xa01, action)
	frame := ethernetFrame()
	gtaRoot(t, m, table)
	postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 0, false, frame))
	// Simulate the remote host reporting its enabled VF after the initial hello.
	m.hostFunctions.count = 1
	m.hostFunctions.ports[1].enabled = true
	if _, err := m.forwardSwitch(switchPacket{source: 0xffff, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 0 {
		t.Fatal("TX RTC processed wire RX")
	}
	if _, err := m.forwardSwitch(switchPacket{source: m.managerVport(), frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatalf("local vport did not receive unchanged frame: entries=%d cqe=%x count=%d gate=%v enabled=%v admin=%d", len(leaf.entries), mem.data[0x4003f], m.hostFunctions.count, m.hostFunctions.gate, m.hostFunctions.ports[1].enabled, m.hostFunctions.ports[1].port.vportAdmin)
	}
	postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 2, true, frame))
	if _, err := m.forwardSwitch(switchPacket{source: m.managerVport(), frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("deleted local vport entry still forwarded")
	}
}
