// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestHWSDefaultMissPreservesQueuedRTC(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, _, target, root, group := ownedNICGraph(t)
	mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, ethernetFrame()))
	reset := missModify(uid, target, 1, 0, 0, 0)
	reset[16] = 0
	mustCommand(t, m, 0x93c, reset)
	if m.tables[target].rtcs[0] != rtc {
		t.Fatal("DEFAULT disconnected RTC")
	}
	frame := ethernetFrame()
	before := m.cqs[1].producer
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[1].producer != before+1 || !bytes.Equal(mem.data[0x64000:0x64036], frame[6:]) {
		t.Fatal("DEFAULT lost programmed hit")
	}
	assertDestroyReference(t, m, 0xa03, hwsRequest(uid, hwsRTC, rtc, 16))
	// Explicit combined selector may clear bindings; miss-only DEFAULT may not.
	reset[15] = 3
	mustCommand(t, m, 0x93c, reset)
	if m.tables[target].rtcs != [2]uint32{} {
		t.Fatal("explicit unbind ignored")
	}
	postTagReceive(mem, m)
	before = m.cqs[1].producer
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[1].producer != before {
		t.Fatal("unbound default delivered")
	}
}
func TestHWSMissLowerLevelQueuedForwarding(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
	fallback, fg := ownedTable(t, m, uid, 4, 0)
	rule := entryJump(uid, fallback, fg, 0)
	binary.BigEndian.PutUint32(rule[832:], 0xffff)
	mustCommand(t, m, 0x936, rule)
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	mustCommand(t, m, 0x93c, missModify(uid, target, 1, fallback, 0, 0))
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("lower-level miss did not forward")
	}
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, ethernetFrame()))
	mustCommand(t, m, 0x93c, missModify(uid, target, 3, 0, 0, rtc))
	if m.tables[target].rtcs[1] != rtc {
		t.Fatal("combined DEFAULT lost selected RTC")
	}
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 2 {
		t.Fatal("DEFAULT lost hit")
	}
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, true, ethernetFrame()))
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 2 {
		t.Fatal("DEFAULT retained old miss destination")
	}
}
func TestHWSMissLevelCyclesAndLegacyAtomicity(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	a := graphTable(t, m, uid, 7, true)
	b := graphTable(t, m, uid, 7, true)
	c := graphTable(t, m, uid, 2, true)
	mustCommand(t, m, 0x93c, missModify(uid, a, 1, b, 0, 0))
	mustCommand(t, m, 0x93c, missModify(uid, b, 1, c, 0, 0))
	rtc := mustCommand(t, m, 0xa00, rtcRequest(t, m, uid, 0xa))
	before := bytes.Clone(m.tables[c].context)
	ownerStatus(t, m, 0x93c, missModify(uid, c, 3, a, rtc, 0), 16, 3)
	if !bytes.Equal(before, m.tables[c].context) || m.tables[c].rtcs != [2]uint32{} {
		t.Fatal("cycle partially published")
	}
	// Legacy kernel CREATE permits a backward edge. Later increasing-level
	// MODIFY must not close that cycle, including when reached from an HWS FT.
	low := graphTable(t, m, 0, 0, false)
	create := steeringRequest(0, 64)
	create[16], create[24], create[25] = 4, 1, 2
	binary.BigEndian.PutUint32(create[28:], low)
	high := mustCommand(t, m, 0x930, create)
	hws := graphTable(t, m, 0, 8, true)
	mustCommand(t, m, 0x93c, missModify(0, hws, 1, high, 0, 0))
	before = bytes.Clone(m.tables[low].context)
	ownerStatus(t, m, 0x93c, missModify(0, low, 1, high, 0, 0), 16, 3)
	if !bytes.Equal(before, m.tables[low].context) {
		t.Fatal("legacy cycle changed miss")
	}
	ownerStatus(t, m, 0x93c, missModify(0, low, 1, hws, 0, 0), 16, 3)  // legacy->RTC still unsupported
	ownerStatus(t, m, 0x93c, missModify(0, high, 1, low, 0, 0), 16, 3) // legacy decreasing update still invalid
}
func TestHWSMissIgnoreLevelCapability(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for _, group := range []uint16{7, 8} {
		for _, mode := range []uint16{0, 1} {
			for _, owner := range []uint16{0, uid} {
				in := steeringRequest(owner, 16)
				binary.BigEndian.PutUint16(in[6:], group<<1|mode)
				out := ownerStatus(t, m, 0x100, in, 4112, 0)
				if out[93]&1 == 0 || group == 7 && out[285]&1 == 0 {
					t.Fatal("RTC ignore-level capability absent")
				}
				if group == 7 && out[349]&1 != 0 {
					t.Fatal("RDMA capability broadened")
				}
			}
		}
	}
	m.switchID = 0
	for _, group := range []uint16{7, 8} {
		in := make([]byte, 16)
		binary.BigEndian.PutUint16(in[6:], group<<1|1)
		out := firmware(t, m, 0x100, in, 4112)
		if out[0] == 0 && (out[93]&1 != 0 || group == 7 && out[285]&1 != 0) {
			t.Fatal("nonmanager advertised capability")
		}
	}
}

func TestHWSDefaultMissNICTransmit(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, target, _, wire, key := txFixture(t)
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, ethernetFrame()))
	in := missModify(uid, target, 1, 0, 0, 0)
	in[16] = 1
	mustCommand(t, m, 0x93c, in)
	if m.tables[target].rtcs[0] != rtc {
		t.Fatal("TX DEFAULT disconnected RTC")
	}
	postTX(t, m, mem, wire, key, 0, ethernetFrame())
	if len(link.tx) != 1 || m.cqs[2].producer != 1 {
		t.Fatal("TX DEFAULT lost ALLOW SEND")
	}
}
func TestHWSMissHiddenFallbackAndDirections(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	a := graphTable(t, m, uid, 7, true)
	b := graphTable(t, m, uid, 7, true)
	exit := graphTable(t, m, uid, 0, false)
	makeRTC := func(direction byte, miss uint32) uint32 {
		in := rtcRequest(t, m, uid, direction)
		binary.BigEndian.PutUint32(in[60:], miss)
		return mustCommand(t, m, 0xa00, in)
	}

	both := makeRTC(0xc, exit)
	mustCommand(t, m, 0x93c, missModify(uid, a, 3, b, both, both))
	mustCommand(t, m, 0x93c, missModify(uid, b, 1, a, 0, 0))
	before := bytes.Clone(m.tables[a].context)
	ownerStatus(t, m, 0x93c, rtcBind(uid, a, 0, 0), 16, 3)
	if !bytes.Equal(before, m.tables[a].context) || m.tables[a].rtcs != [2]uint32{both, both} {
		t.Fatal("hidden fallback cycle partially unbound")
	}
	mustCommand(t, m, 0x93c, missModify(uid, a, 3, 0, 0, 0))
	mustCommand(t, m, 0x93c, missModify(uid, b, 3, 0, 0, 0))
	rxB := makeRTC(0xa, b)
	txA := makeRTC(0xb, a)
	rxA := makeRTC(0xa, a)
	mustCommand(t, m, 0x93c, rtcBind(uid, a, rxB, 0))
	mustCommand(t, m, 0x93c, rtcBind(uid, b, 0, txA))
	before = bytes.Clone(m.tables[b].context)
	ownerStatus(t, m, 0x93c, rtcBind(uid, b, rxA, txA), 16, 3)
	if !bytes.Equal(before, m.tables[b].context) || m.tables[b].rtcs != [2]uint32{0, txA} {
		t.Fatal("RX cycle changed independent TX binding")
	}
}

func TestHWSFDBDefaultManagerMissRetainsRTC(t *testing.T) {
	m, mem, _, uid, pd, _, _, _, tir := ownedReceiveFixture(t)
	sq := uint32(1)
	uar := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "uar_page")
	rtc, _ := fdbTIRGraph(t, m, uid, pd, 0xa, tir)
	target := graphTable(t, m, uid, 254, true)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, rtc, 0))
	terminal, tg := ownedTable(t, m, uid, 4, 255)
	rule := entryJump(uid, terminal, tg, 0)
	binary.BigEndian.PutUint32(rule[832:], uint32(m.managerVport()))
	mustCommand(t, m, 0x936, rule)
	root, rg := ownedTable(t, m, 0, 4, 0)
	gtaRoot(t, m, root)
	mustCommand(t, m, 0x936, entryJump(0, root, rg, target))
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, ethernetFrame()))
	// Vendor FDB default-reset uses an ordinary terminal manager FT, not DEFAULT.
	mustCommand(t, m, 0x93c, missModify(uid, target, 1, terminal, 0, 0))
	if m.tables[target].rtcs[0] != rtc {
		t.Fatal("FDB manager miss disconnected RTC")
	}
	del := steeringRequest(uid, 64)
	del[16] = 4
	binary.BigEndian.PutUint32(del[20:], terminal)
	assertDestroyReference(t, m, 0x931, del)
	for i := 0; i < 2; i++ {
		if i == 1 {
			binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, true, ethernetFrame()))
		}
		postTagReceive(mem, m)
		before := m.cqs[1].producer
		if _, err := m.forwardSwitch(switchPacket{source: 0xffff, frame: ethernetFrame()}); err != nil {
			t.Fatal(err)
		}
		if m.cqs[1].producer != before+1 {
			t.Fatal("FDB RTC hit or terminal manager miss lost receive")
		}
	}
	mustCommand(t, m, 0x938, del)
	gdel := bytes.Clone(del)
	binary.BigEndian.PutUint32(gdel[24:], tg)
	mustCommand(t, m, 0x934, gdel)
	assertDestroyReference(t, m, 0x931, del) // Only the incoming miss reference remains.
	mustCommand(t, m, 0x93c, missModify(uid, target, 1, 0, 0, 0))
	mustCommand(t, m, 0x931, del)
}
