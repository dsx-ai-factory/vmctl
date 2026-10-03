// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"testing"
)

func hwsCounterWQE(t *testing.T, sq, rtc uint32, index uint16, offset uint32) []byte {
	t.Helper()
	// Actual first failing SQ10/RTC18 WQE from live52, with fixture IDs/slots.
	w, err := hex.DecodeString("0000002c00000a08000000080000001200000000800000120000000f00000007000000080000000900000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	// Keep the128-byte wire WQE; literal length checked to avoid padding fixtures.
	if len(w) != 128 {
		t.Fatalf("captured WQE length%d", len(w))
	}
	binary.BigEndian.PutUint16(w[1:], index)
	binary.BigEndian.PutUint32(w[4:], sq<<8|8)
	binary.BigEndian.PutUint32(w[12:], rtc)
	for i := 0; i < 5; i++ {
		n := uint32(i)
		if i == 0 {
			n |= 4 << 29
		}
		binary.BigEndian.PutUint32(w[20+i*4:], n)
	}
	binary.BigEndian.PutUint32(w[64:], offset)
	return w
}
func TestHWSCounterCapturedTrafficASOAndLifetime(t *testing.T) {
	m, mem, link, uid, uar, sq, old, target, root, group := userEntryFixture(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	def := hwsRequest(uid, hwsDefiner, 0, 144)
	def[35], def[51] = 61, 149
	binary.BigEndian.PutUint32(def[132:], 0xffffffff)
	did := mustCommand(t, m, 0xa00, def)
	ri := hwsRequest(uid, hwsRTC, 0, 144)
	copy(ri[16:], m.hwsLeaves[resourceKey{hwsRTC, old}].context[:])
	binary.BigEndian.PutUint32(ri[44:], did)
	rtc := mustCommand(t, m, 0xa00, ri)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
	stc := binary.BigEndian.Uint32(ri[48:])
	base := mustCommand(t, m, 0x939, counterPDRequest(uid, pd, 2))
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 0, 0x14, 0, base))
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	userPostGTA(t, m, mem, uar, sq, hwsCounterWQE(t, sq, rtc, 0, 0))
	if mem.data[0x4003f] != 0 {
		t.Fatal("captured COUNTER rule rejected")
	}
	frame := ethernetFrame()
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	var miss [32]byte
	binary.BigEndian.PutUint32(miss[24:], 1)
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame, metadata: &miss}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) || m.flowCounters[base].packets != 1 || m.flowCounters[base].octets != uint64(len(frame)) {
		t.Fatal("hit/miss counter accounting wrong")
	}
	// Query through real owned ASO DMA, not merely the model's in-memory value.
	u := steeringRequest(uid, 64)
	binary.BigEndian.PutUint64(u[40:], 2)
	binary.BigEndian.PutUint64(u[48:], 0x60003)
	binary.BigEndian.PutUint64(u[56:], 0x64003)
	mid := mustCommand(t, m, 0xa08, u)
	key := mustCommand(t, m, 0x200, registeredKeyInput(uid, pd, mid))<<8 | 0x77
	userPostGTA(t, m, mem, uar, sq, counterASOWQE(sq, base, key, 2))
	got := append(append([]byte{}, mem.data[0x60ffa:0x61000]...), mem.data[0x64000:0x6403a]...)
	if binary.BigEndian.Uint64(got) != 1 || binary.BigEndian.Uint64(got[8:]) != uint64(len(frame)) {
		t.Fatal("queued ASO did not read counted packet")
	}
	ownerStatus(t, m, 0x93a, resourceIn(uid, base), 16, 6)
	ownerStatus(t, m, 0xa01, stcModify(uid, stc, 0, 0, 0, 0), 16, 6)
	del := gtaWQE(sq, rtc, 4, true, frame)
	clear(del[96:])
	userPostGTA(t, m, mem, uar, sq, del)
	if mem.data[0x400bf] != 0 {
		t.Fatal("counter rule delete CQ failed")
	}
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if m.flowCounters[base].packets != 1 || len(link.tx) != 1 {
		t.Fatal("deleted rule counted or forwarded")
	}
	// Descriptor alone pins the bulk; clearing it after deletion releases it.
	ownerStatus(t, m, 0x93a, resourceIn(uid, base), 16, 6)
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 0, 0, 0, 0))
	mustCommand(t, m, 0x93a, resourceIn(uid, base))
}

func TestHWSCounterOffsetsDomainsAndAtomicErrors(t *testing.T) {
	for _, domain := range []byte{0xa, 0xb, 0xc} {
		for _, badCase := range []string{"extent", "overflow", "reserved", "nop", "pd", "delete"} {
			t.Run(fmt.Sprintf("%x_%s", domain, badCase), func(t *testing.T) {
				m, mem, link, uid, uar, sq, _, target, root, group := userEntryFixture(t)
				pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
				ri := rtcRequest(t, m, uid, domain)
				binary.BigEndian.PutUint32(ri[32:], pd)
				si := hwsRequest(uid, hwsSTC, 0, 144)
				si[12], si[33] = 3, domain
				stc := mustCommand(t, m, 0xa00, si)
				binary.BigEndian.PutUint32(ri[48:], stc)
				for i, pos := range []byte{0, 3, 5, 6, 7} {
					action := byte(0)
					if i == 1 {
						action = 0x86
					}
					mustCommand(t, m, 0xa01, stcModify(uid, stc, uint32(i), action, pos, 0))
				}
				rtc := mustCommand(t, m, 0xa00, ri)
				rx, tx := uint32(0), rtc
				if domain == 0xa {
					rx, tx = rtc, 0
				}
				if domain == 0xc {
					rx = rtc
				}
				mustCommand(t, m, 0x93c, rtcBind(uid, target, rx, tx))
				jump := entryJump(0, root, group, target)
				if domain == 0xa {
					set(section(jump[64:], "flow_context", "match_value")[64:], "fte_match_set_misc", "source_port", 0xffff)
				}
				mustCommand(t, m, 0x936, jump)
				base := mustCommand(t, m, 0x939, counterPDRequest(uid, pd, 2))
				mustCommand(t, m, 0x939, counterPDRequest(uid, pd, 2)) // adjacent bulk must remain inaccessible by offset
				mustCommand(t, m, 0xa01, stcModify(uid, stc, 0, 0x14, 0, base+1))
				userPostGTA(t, m, mem, uar, sq, hwsCounterWQE(t, sq, rtc, 0, 1))
				if mem.data[0x4003f] != 0 {
					t.Fatal("interior base+offset rejected")
				}
				bad := hwsCounterWQE(t, sq, rtc, 2, 1)
				switch badCase {
				case "extent":
					binary.BigEndian.PutUint32(bad[64:], 3)
				case "overflow":
					binary.BigEndian.PutUint32(bad[64:], 0xffffffff)
				case "reserved":
					bad[68] = 1
				case "nop":
					mustCommand(t, m, 0xa01, stcModify(uid, stc, 5, 0, 0, 0))
					binary.BigEndian.PutUint32(bad[20:], 4<<29|5)
				case "pd":
					otherPD := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
					otherCounter := mustCommand(t, m, 0x939, counterPDRequest(uid, otherPD, 2))
					mustCommand(t, m, 0xa01, stcModify(uid, stc, 5, 0x14, 0, otherCounter))
					binary.BigEndian.PutUint32(bad[20:], 4<<29|5)
				case "delete":
					binary.BigEndian.PutUint32(bad[16:], 1<<28)
					clear(bad[20:40])
				}
				userPostGTA(t, m, mem, uar, sq, bad)
				if mem.data[0x4007f] != 0xd0 {
					t.Fatal("invalid counter operand succeeded")
				}
				source := uint16(0)
				if domain == 0xa {
					source = 0xffff
				}
				if _, err := m.forwardSwitch(switchPacket{source: source, frame: ethernetFrame()}); err != nil {
					t.Fatal(err)
				}
				if len(link.tx) != 1 || m.flowCounters[base+2].packets != 1 || m.flowCounters[base+1].packets != 0 {
					t.Fatalf("bad replacement tx=%d selected=%d other=%d", len(link.tx), m.flowCounters[base+2].packets, m.flowCounters[base+1].packets)
				}
			})
		}
	}
}
func TestHWSCounterCQFailureAndRXUnsupported(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
	stc := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
	// Legacy unbound-to-PD counters remain valid, with UID protection.
	base := mustCommand(t, m, 0x939, steeringRequest(uid, 16))
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 0, 0x14, 0, base))
	other := steeringUID(t, m)
	ownerStatus(t, m, 0xa01, stcModify(other, stc, 0, 0x14, 0, base), 16, 3)
	foreign := mustCommand(t, m, 0x939, steeringRequest(other, 16))
	ownerStatus(t, m, 0xa01, stcModify(uid, stc, 5, 0x14, 0, foreign), 16, 3)
	w := hwsCounterWQE(t, sq, rtc, 0, 0)
	copy(mem.data[0x50000:], w)
	binary.BigEndian.PutUint32(mem.data[0x31004:], 2)
	mem.failWrite = 0x4003f
	var db [8]byte
	binary.BigEndian.PutUint32(db[4:], sq<<8|1)
	if err := m.Write(uint64(uar)<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleEvents(); err == nil {
		t.Fatal("CQ failure hidden")
	}
	if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 0 || m.flowCounters[base].packets != 0 || m.objects[resourceKey{0x904, sq}].consumer != 0 {
		t.Fatal("CQ failure installed/counted")
	}
	mem.failWrite = ^uint64(0)
	resetGTAQueue(t, m, sq)
	userPostGTA(t, m, mem, uar, sq, w)
	if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 1 || m.flowCounters[base].packets != 0 {
		t.Fatal("CQ retry counted instead of installing")
	}

	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || m.flowCounters[base].packets != 1 {
		t.Fatal("CQ retry rule did not count actual packet")
	}
	// Fully valid RX graph: rejection must be the unsupported accounting
	// domain, not a missing destination/STC or invalid operand elsewhere.
	rxM, rxMem, _, rxUID, rxUAR, rxSQ, rxRTC, rxSTC, _, _, _ := ownedNICGraph(t)
	rxPD := get32(rxM.objects[resourceKey{0x904, rxSQ}].context[48:], "wq", "pd")
	rxCounter := mustCommand(t, rxM, 0x939, counterPDRequest(rxUID, rxPD, 2))
	mustCommand(t, rxM, 0xa01, stcModify(rxUID, rxSTC, 0, 0x14, 0, rxCounter))
	userPostGTA(t, rxM, rxMem, rxUAR, rxSQ, hwsCounterWQE(t, rxSQ, rxRTC, 0, 0))
	if rxMem.data[0x4003f] != 0xd0 || len(rxM.hwsLeaves[resourceKey{hwsRTC, rxRTC}].entries) != 0 {
		t.Fatal("unimplemented RX counter accepted")
	}

}
func TestHWSCounterTXRetryAndDrop(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, _, stc, wire, key := txFixture(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	base := mustCommand(t, m, 0x939, counterPDRequest(uid, pd, 2))
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 0, 0x14, 0, base))
	userPostGTA(t, m, mem, uar, sq, hwsCounterWQE(t, sq, rtc, 0, 0))
	link.blocked = true
	postTX(t, m, mem, wire, key, 0, ethernetFrame())
	if m.flowCounters[base].packets != 0 || m.cqs[2].producer != 0 {
		t.Fatal("blocked TX counted")
	}
	ringSend(t, m, wire)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	link.blocked = false
	ringSend(t, m, wire)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || m.flowCounters[base].packets != 1 || m.cqs[2].producer != 1 {
		t.Fatal("TX retry counted incorrectly")
	}
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 5, 0x83, 3, 0))
	drop := hwsCounterWQE(t, sq, rtc, 2, 0)
	binary.BigEndian.PutUint32(drop[24:], 5)
	userPostGTA(t, m, mem, uar, sq, drop)
	postTX(t, m, mem, wire, key, 1, ethernetFrame())
	if len(link.tx) != 1 || m.flowCounters[base].packets != 2 || m.flowCounters[base].octets != uint64(2*len(ethernetFrame())) || m.cqs[2].producer != 2 {
		t.Fatal("terminal DROP accounting wrong")
	}
}
