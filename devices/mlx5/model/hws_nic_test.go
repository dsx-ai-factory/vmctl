// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func nicHWSFixture(t *testing.T) (*Model, *memory, *testLink, uint32, uint32, uint32, uint32, uint32) {
	t.Helper()
	m, mem, link, sqn, old, _ := gtaFixture(t)
	original := m.hwsLeaves[resourceKey{hwsRTC, old}]
	pd := binary.BigEndian.Uint32(original.context[16:20])
	key := make([]byte, 272)
	for name, value := range map[string]uint64{"pd": uint64(pd), "qpn": 0xffffff, "lr": 1, "lw": 1, "length64": 1, "mkey_7_0": 0x44} {
		set(key[16:80], "mkc", name, value)
	}
	mid := mustCommand(t, m, 0x200, key)
	eq := get32(m.cqs[1].context[:], "cqc", "c_eqn_or_apu_element")
	cq := make([]byte, 280)
	for name, value := range map[string]uint64{"log_cq_size": 2, "uar_page": 2, "c_eqn_or_apu_element": uint64(eq), "dbr_addr": 0x30008} {
		set(cq[16:80], "cqc", name, value)
	}
	binary.BigEndian.PutUint64(cq[272:], 0x41000)
	cqn := mustCommand(t, m, 0x400, cq)
	rq := make([]byte, 280)
	set(rq[32:], "rqc", "cqn", uint64(cqn))
	set(rq[32:], "rqc", "vsd", 1)
	for name, value := range map[string]uint64{"pd": uint64(pd), "wq_type": 1, "log_wq_stride": 4, "log_wq_sz": 2, "dbr_addr": 0x30018} {
		set(rq[80:], "wq", name, value)
	}
	binary.BigEndian.PutUint64(rq[272:], 0x51000)
	rqn := mustCommand(t, m, 0x908, rq)
	ready := make([]byte, 272)
	binary.BigEndian.PutUint32(ready[8:], rqn)
	set(ready[32:], "rqc", "state", 1)
	mustCommand(t, m, 0x909, ready)
	binary.BigEndian.PutUint32(mem.data[0x51000:], 2048)
	binary.BigEndian.PutUint32(mem.data[0x51004:], mid<<8|0x44)
	binary.BigEndian.PutUint64(mem.data[0x51008:], 0x61000)
	binary.BigEndian.PutUint32(mem.data[0x30018:], 1)
	td := mustCommand(t, m, 0x816, make([]byte, 16))
	tir := make([]byte, 272)
	set(tir[32:], "tirc", "transport_domain", uint64(td))
	set(tir[32:], "tirc", "inline_rqn", uint64(rqn))
	tid := mustCommand(t, m, 0x900, tir)
	ste := hwsRequest(0, hwsSTE, 0, 144)
	ste[12] = 3
	steID := mustCommand(t, m, 0xa00, ste)
	stc := hwsRequest(0, hwsSTC, 0, 144)
	stc[12] = 3
	stcID := mustCommand(t, m, 0xa00, stc)
	for i, pos := range []byte{0, 3, 5, 6, 7} {
		action := byte(0)
		dest := uint32(0)
		if i == 1 {
			action = 0x81
			dest = tid
		}
		mustCommand(t, m, 0xa01, stcModify(0, stcID, uint32(i), action, pos, dest))
	}
	create := hwsRequest(0, hwsRTC, 0, 144)
	copy(create[16:], original.context[:])
	create[32] = 0x10
	create[41] = 0
	binary.BigEndian.PutUint32(create[48:], stcID)
	binary.BigEndian.PutUint32(create[52:], steID)
	rtc := mustCommand(t, m, 0xa00, create)
	table := make([]byte, 64)
	table[26] = 0x80
	tableID := mustCommand(t, m, 0x930, table)
	bind := rtcBind(0, tableID, rtc, 0)
	bind[16] = 0
	mustCommand(t, m, 0x93c, bind)
	root := make([]byte, 64)
	binary.BigEndian.PutUint32(root[20:], tableID)
	mustCommand(t, m, 0x92f, root)
	return m, mem, link, sqn, rtc, stcID, tid, rqn
}

func TestHWSNICQueuedReceive(t *testing.T) {
	m, mem, link, sqn, rtc, _, _, _ := nicHWSFixture(t)
	frame := ethernetFrame()
	postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 0, false, frame))
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if mem.data[0x4103f] != 0x20 || !bytes.Equal(mem.data[0x61000:0x61000+len(frame)], frame) {
		t.Fatal("NIC HWS failed to deliver DMA/CQE")
	}
}

func TestHWSNICEditedReparseThroughReceive(t *testing.T) {
	for _, mode := range []struct {
		name     string
		rtc, stc byte
	}{{"static", 0x10, 0}, {"dynamic", 0, 2}, {"ignore", 0, 0}} {
		t.Run(mode.name, func(t *testing.T) {
			m, mem, link, sqn, old, stc, _, _ := nicHWSFixture(t)
			create := hwsRequest(0, hwsRTC, 0, 144)
			copy(create[16:], m.hwsLeaves[resourceKey{hwsRTC, old}].context[:])
			create[32] = mode.rtc
			rtc := mustCommand(t, m, 0xa00, create)
			bind := rtcBind(0, m.rootTable, rtc, 0)
			bind[16] = 0
			mustCommand(t, m, 0x93c, bind)
			def := hwsRequest(0, hwsDefiner, 0, 144)
			def[35] = 61
			def[67], def[66], def[143], def[142] = 6, 7, 0xff, 0xff
			did := mustCommand(t, m, 0xa00, def)
			binary.BigEndian.PutUint32(create[44:], did)
			binary.BigEndian.PutUint32(create[56:], 4)
			nextRTC := mustCommand(t, m, 0xa00, create)
			table := make([]byte, 64)
			table[25], table[26] = 1, 0x80
			next := mustCommand(t, m, 0x930, table)
			bind = rtcBind(0, next, nextRTC, 0)
			bind[16] = 0
			mustCommand(t, m, 0x93c, bind)
			mustCommand(t, m, 0xa01, etherTypeSTC(0, stc, 5, mode.stc))
			mustCommand(t, m, 0xa01, stcModify(0, stc, 6, 0x82, 3, next))
			frame := ethernetFrame()
			binary.BigEndian.PutUint16(frame[12:], 0x88b5)
			binary.BigEndian.PutUint16(frame[16:], 0x88f7)
			before := bytes.Clone(frame)
			down := gtaWQE(sqn, nextRTC, 0, false, frame)
			clear(down[96:])
			down[127], down[126] = 0x88, 0xf7
			postGTA(t, m, mem, sqn, down)
			edit := gtaWQE(sqn, rtc, 2, false, frame)
			binary.BigEndian.PutUint32(edit[20:], 3<<29)
			binary.BigEndian.PutUint32(edit[24:], 6)
			binary.BigEndian.PutUint32(edit[32:], 5)
			binary.BigEndian.PutUint32(edit[36:], 0)
			binary.BigEndian.PutUint32(edit[92:], 0x8100)
			postGTA(t, m, mem, sqn, edit)
			if mem.data[0x4007f] != 0 {
				t.Fatal("NIC edit activation failed")
			}
			link.rx = append(link.rx, frame)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(frame, before) {
				t.Fatal("NIC edit changed caller frame")
			}
			if mode.name == "ignore" {
				if m.cqs[2].producer != 0 {
					t.Fatal("IGNORE reparsed or consumed receive buffer")
				}
			} else {
				want := bytes.Clone(frame)
				binary.BigEndian.PutUint16(want[12:], 0x8100)
				if mem.data[0x4103f] != 0x20 || !bytes.Equal(mem.data[0x61000:0x61000+len(want)], want) {
					t.Fatal("edited/reparsed frame not received intact")
				}
			}
			beforeCQ := m.cqs[2].producer
			postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 4, true, frame))
			link.rx = append(link.rx, frame)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if m.cqs[2].producer != beforeCQ {
				t.Fatal("deleted NIC rule produced receive completion")
			}
		})
	}
}

func TestHWSNICAuthorityDirectionsAndReferences(t *testing.T) {
	m, _, _, _, rtc, stc, tir, rq := nicHWSFixture(t)
	uid := steeringUID(t, m)
	for _, kind := range []uint16{hwsSTC, hwsSTE} {
		mustCommand(t, m, 0xa00, hwsRequest(uid, kind, 0, 144)) // UID-owned NIC_RX leaves are now supported.
		tx := hwsRequest(0, kind, 0, 144)
		tx[33] = 2
		ownerStatus(t, m, 0xa00, tx, 16, 3)
	}
	create := hwsRequest(uid, hwsRTC, 0, 144)
	copy(create[16:], m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[:])
	ownerStatus(t, m, 0xa00, create, 16, 3)
	bad := rtcBind(0, m.rootTable, 0, rtc)
	bad[16] = 0
	ownerStatus(t, m, 0x93c, bad, 16, 3)
	fdb := rtcRequest(t, m, 0, 0xa)
	other := mustCommand(t, m, 0xa00, fdb)
	bad = rtcBind(0, m.rootTable, other, 0)
	bad[16] = 0
	ownerStatus(t, m, 0x93c, bad, 16, 3)
	for _, action := range []byte{0x85, 0x86} {
		ownerStatus(t, m, 0xa01, stcModify(0, stc, 5, action, 3, 0), 16, 3)
	}
	ownerStatus(t, m, 0xa01, stcModify(0, stc, 5, 0x84, 3, 0), 16, 0) // Native NIC_RX default is DROP.
	destroy := make([]byte, 16)
	binary.BigEndian.PutUint32(destroy[8:], tir)
	ownerStatus(t, m, 0x902, destroy, 16, 6)
	binary.BigEndian.PutUint32(destroy[8:], rq)
	ownerStatus(t, m, 0x90a, destroy, 16, 6)
	mustCommand(t, m, 0xa01, stcModify(0, stc, 1, 0x83, 3, 0))
	binary.BigEndian.PutUint32(destroy[8:], tir)
	mustCommand(t, m, 0x902, destroy)
	ownerStatus(t, m, 0xa01, stcModify(0, stc, 1, 0x81, 3, tir), 16, 3)
	m.resetResources()
	if len(m.hwsLeaves) != 0 || len(m.objects) != 0 {
		t.Fatal("reset retained NIC graph")
	}
}

func TestHWSNICReceiveBackpressureAndDMAError(t *testing.T) {
	m, mem, link, sqn, rtc, _, _, rqn := nicHWSFixture(t)
	frame := ethernetFrame()
	postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 0, false, frame))
	m.cqs[2].producer = 4
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.objects[resourceKey{0x908, rqn}].consumer != 0 || !allZero(mem.data[0x61000:0x61040]) {
		t.Fatal("full CQ consumed receive or wrote packet")
	}
	m.cqs[2].producer = 0
	mem.failWrite = 0x61000
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err == nil {
		t.Fatal("receive DMA error was hidden")
	}
	if m.cqs[2].producer != 0 || get(m.objects[resourceKey{0x908, rqn}].context, "rqc", "state") != 3 {
		t.Fatal("DMA failure published success or kept RQ ready")
	}
	mem.failWrite = ^uint64(0)
	ready := make([]byte, 272)
	binary.BigEndian.PutUint32(ready[8:], rqn)
	ready[8] |= 0x30
	set(ready[32:], "rqc", "state", 1)
	mustCommand(t, m, 0x909, ready)
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[2].producer != 1 {
		t.Fatal("receive failed to recover")
	}
}

func TestHWSNICQueuedDropAndNoBuffer(t *testing.T) {
	m, mem, link, sqn, rtc, stc, _, rqn := nicHWSFixture(t)
	frame := ethernetFrame()
	mustCommand(t, m, 0xa01, stcModify(0, stc, 5, 0x83, 3, 0))
	drop := gtaWQE(sqn, rtc, 0, false, frame)
	binary.BigEndian.PutUint32(drop[24:], 5)
	postGTA(t, m, mem, sqn, drop)
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[2].producer != 0 || m.objects[resourceKey{0x908, rqn}].consumer != 0 || !allZero(mem.data[0x61000:0x61040]) {
		t.Fatal("DROP touched receive resources")
	}
	postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 2, false, frame))
	link.rx = append(link.rx, frame, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[2].producer != 1 || m.objects[resourceKey{0x908, rqn}].consumer != 1 {
		t.Fatal("starved RQ consumed an unposted WQE")
	}
}
