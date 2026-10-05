// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func metadataEntry(t *testing.T, m *Model, uid uint16, oldRTC, target uint32, selector byte, mask uint32) uint32 {
	t.Helper()
	def := hwsRequest(uid, hwsDefiner, 0, 144)
	def[35] = 61
	def[16+35] = selector
	binary.BigEndian.PutUint32(def[16+116:], mask)
	did := mustCommand(t, m, 0xa00, def)
	rtc := hwsRequest(uid, hwsRTC, 0, 144)
	copy(rtc[16:], m.hwsLeaves[resourceKey{hwsRTC, oldRTC}].context[:])
	binary.BigEndian.PutUint32(rtc[44:], did)
	id := mustCommand(t, m, 0xa00, rtc)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, id))
	root := graphTable(t, m, 0, 0, false)
	group := steeringRequest(0, 1024)
	group[16] = 4
	binary.BigEndian.PutUint32(group[20:], root)
	gid := mustCommand(t, m, 0x933, group)
	gtaRoot(t, m, root)
	mustCommand(t, m, 0x936, entryJump(0, root, gid, target))
	return id
}
func metadataWQE(sqn, rtc uint32, index uint16, remove bool, value uint32) []byte {
	w := gtaWQE(sqn, rtc, index, remove, ethernetFrame())
	clear(w[96:])
	binary.BigEndian.PutUint32(w[116:], value)
	return w
}
func TestHWSQueuedC0SeparatesIdenticalRepresentorFrames(t *testing.T) {
	m, mem, link, uid, uar, sqn, oldRTC, target, _, _ := userEntryFixture(t)
	ports := []uint16{SFBaseID, SFBaseID + 1}
	for i, port := range ports {
		mustCommand(t, m, opAllocSF, sfRequest(port, 16))
		table, group := ingressTable(t, m, port, 0)
		header := metadataAlloc(0, 0, 0x1234a5c3+uint32(i)*0x10)
		header[12] = 3 // zero length encodes 32 bits.
		hid := mustCommand(t, m, 0x940, header)
		mustCommand(t, m, 0x936, ingressRule(port, table, group, 0x41, hid))
		ingressRoot(t, m, port, table)
	}
	rtc := metadataEntry(t, m, uid, oldRTC, target, 148, 0xffff00f0)
	userPostGTA(t, m, mem, uar, sqn, metadataWQE(sqn, rtc, 0, false, 0x123400c0))
	if mem.data[0x4003f] != 0 {
		t.Fatal("C0 activation failed")
	}
	frame := ethernetFrame()
	for _, port := range ports {
		if _, err := m.forwardSwitch(switchPacket{source: port, frame: frame}); err != nil {
			t.Fatal(err)
		}
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("C0 did not isolate identical frames using ingress metadata")
	}
	userPostGTA(t, m, mem, uar, sqn, metadataWQE(sqn, rtc, 2, true, 0x123400c0))
	if _, err := m.forwardSwitch(switchPacket{source: ports[0], frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("deleted C0 rule still forwarded")
	}
}
func TestHWSQueuedGVMIUsesQueriedFunctionIdentity(t *testing.T) {
	m, mem, link, uid, uar, sqn, oldRTC, target, _, _ := userEntryFixture(t)
	ports := []uint16{SFBaseID, SFBaseID + 1}
	for _, port := range ports {
		mustCommand(t, m, opAllocSF, sfRequest(port, 16))
	}
	query := sfRequest(ports[0], 16)
	query[8] = 0x80
	caps := firmware(t, m, 0x100, query, 4112)
	if caps[0] != 0 {
		t.Fatal("source identity query failed")
	}
	gvmi := uint32(get(caps[16:], "cmd_hca_cap", "vhca_id"))
	if gvmi == uint32(ports[0]) {
		t.Fatal("fixture does not distinguish GVMI from port number")
	}
	rtc := metadataEntry(t, m, uid, oldRTC, target, 28, 0xffff)
	userPostGTA(t, m, mem, uar, sqn, metadataWQE(sqn, rtc, 0, false, gvmi))
	if mem.data[0x4003f] != 0 {
		t.Fatal("GVMI activation failed")
	}
	frame := ethernetFrame()
	for _, port := range []uint16{ports[0], ports[1], 0xffff, 0x1234} {
		if _, err := m.forwardSwitch(switchPacket{source: port, frame: frame}); err != nil {
			t.Fatal(err)
		}
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("GVMI did not isolate source functions")
	}
	userPostGTA(t, m, mem, uar, sqn, metadataWQE(sqn, rtc, 2, true, gvmi))
	if _, err := m.forwardSwitch(switchPacket{source: ports[0], frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("deleted GVMI rule still forwarded")
	}
}

func TestHWSMetadataSelectorByteOrderAndPartialMasks(t *testing.T) {
	_, m, _, _ := hostFunctionPair(t)
	m.enabled, m.initialized = true, true
	mustCommand(t, m, opAllocSF, sfRequest(SFBaseID, 16))
	in := hwsRequest(0, hwsDefiner, 0, 144)
	in[35] = 61
	in[16+35] = 148 // C0 through DW0, at tag20..23.
	binary.BigEndian.PutUint32(in[16+116:], 0xf00fff0f)
	in[16+51], in[16+50] = 114, 115 // BYTE0, BYTE1 -> tag31,30.
	in[16+127], in[16+126] = 0xff, 0xf0
	id := mustCommand(t, m, 0xa00, in)
	def := m.hwsLeaves[resourceKey{hwsDefiner, id}]
	for _, port := range []uint16{m.managerVport(), 0, 1, SFBaseID, 0xffff} {
		wantGVMI := uint16(0)
		if port != 0xffff {
			query := make([]byte, 16)
			if port != m.managerVport() {
				query[8] = 0x80
				binary.BigEndian.PutUint16(query[10:], port)
			}
			out := firmware(t, m, 0x100, query, 4112)
			if out[0] != 0 {
				t.Fatal("identity query failed")
			}
			wantGVMI = uint16(get(out[16:], "cmd_hca_cap", "vhca_id"))
		}
		match := switchMatch(switchPacket{source: port, frame: ethernetFrame()})
		binary.BigEndian.PutUint32(match[236:], 0x89abcdef)
		tag, selectorErr := m.selectTag(def, match)
		if selectorErr != nil || binary.BigEndian.Uint32(tag[20:24]) != 0x800bcd0f || tag[31] != byte(wantGVMI>>8) || tag[30] != byte(wantGVMI)&0xf0 {
			t.Fatalf("port%x tag=%x selectorErr=%v", port, tag, selectorErr)
		}
	}
	match := switchMatch(switchPacket{source: 0x1234, frame: ethernetFrame()})
	if _, selectorErr := m.selectTag(def, match); selectorErr == nil {
		t.Fatal("unknown source aliased uplink GVMI")
	}
	// Adjacent parser bytes remain unsupported, including fields outside C0..C7.
	for _, selector := range []byte{140, 150, 255} {
		bad := bytes.Clone(in)
		bad[16+35] = selector
		id := mustCommand(t, m, 0xa00, bad)
		if _, selectorErr := m.selectTag(m.hwsLeaves[resourceKey{hwsDefiner, id}], switchMatch(switchPacket{source: m.managerVport(), frame: ethernetFrame()})); selectorErr == nil {
			t.Fatal("unsupported metadata selector accepted")
		}
	}
}
func TestHWSQueuedWireGVMIUsesRXDirection(t *testing.T) {
	m, mem, link, uid, uar, sqn, oldRTC, target, _, _ := userEntryFixture(t)
	// Establish a match-all kernel entry using the tested attachment path.
	metadataEntry(t, m, uid, oldRTC, target, 28, 0xffff)
	in := rtcRequest(t, m, uid, 0xa)
	copy(in[32:36], m.hwsLeaves[resourceKey{hwsRTC, oldRTC}].context[16:20])
	def := hwsRequest(uid, hwsDefiner, 0, 144)
	def[35] = 61
	def[16+51], def[16+50] = 114, 115
	def[16+127], def[16+126] = 0xff, 0xff
	did := mustCommand(t, m, 0xa00, def)
	binary.BigEndian.PutUint32(in[44:], did)
	stc := hwsRequest(uid, hwsSTC, 0, 144)
	stc[12], stc[33] = 3, 0xa
	sid := mustCommand(t, m, 0xa00, stc)
	binary.BigEndian.PutUint32(in[48:], sid)
	for i, pos := range []byte{0, 3, 5, 6, 7} {
		action := byte(0)
		if i == 1 {
			action = 0x86
		}
		mustCommand(t, m, 0xa01, stcModify(uid, sid, uint32(i), action, pos, 0))
	}
	rtc := mustCommand(t, m, 0xa00, in)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, rtc, 0))
	// Uplink GVMI is zero, not the uplink vport number 0xffff.
	userPostGTA(t, m, mem, uar, sqn, metadataWQE(sqn, rtc, 0, false, 0))
	if mem.data[0x4003f] != 0 {
		t.Fatal("RX byte-selector activation failed")
	}
	frame := ethernetFrame()
	for _, port := range []uint16{0xffff, m.managerVport()} {
		if _, err := m.forwardSwitch(switchPacket{source: port, frame: frame}); err != nil {
			t.Fatal(err)
		}
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("RX GVMI rule failed or executed for vport TX")
	}
	userPostGTA(t, m, mem, uar, sqn, metadataWQE(sqn, rtc, 2, true, 0))
	if _, err := m.forwardSwitch(switchPacket{source: 0xffff, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("deleted wire rule forwarded")
	}
}
