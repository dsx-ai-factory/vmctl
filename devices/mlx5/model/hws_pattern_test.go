// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func firstPattern(t *testing.T, uid uint16) []byte {
	t.Helper()
	ops, err := hex.DecodeString("30150000005600003016000000530000311d0010005500006000000000000000304a0008005510006000000000000000300600060055180060000000000000003073000200551e0010150000000000001016000000000000")
	if err != nil {
		t.Fatal(err)
	}
	in := hwsRequest(uid, hwsPattern, 0, 560)
	in[32] = 11
	copy(in[48:], ops)
	return in
}
func patternUDP(t *testing.T) []byte {
	t.Helper()
	ip, err := hex.DecodeString("45ab003c1234400040113b9bc0000201c633640204d2162e00280766")
	if err != nil {
		t.Fatal(err)
	}
	frame := append([]byte(nil), ethernetFrame()[:14]...)
	binary.BigEndian.PutUint16(frame[12:], 0x800)
	frame = append(frame, ip...)
	for i := byte(0); i < 32; i++ {
		frame = append(frame, i)
	}
	return frame
}
func TestHWSPatternQueuedPacketAndLifecycle(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	pat := mustCommand(t, m, 0xa00, firstPattern(t, uid))
	arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 2))
	sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
	st := stcModify(uid, sid, 5, 0x0e, 6, pat)
	binary.BigEndian.PutUint32(st[52:], arg)
	mustCommand(t, m, 0xa01, st)
	assertDestroyReference(t, m, 0xa03, hwsRequest(uid, hwsPattern, pat, 16))
	assertDestroyReference(t, m, 0xa03, hwsRequest(uid, hwsARG, arg, 16))
	frame := patternUDP(t)
	original := bytes.Clone(frame)
	// Use nonzero DW7 to prove 64-byte indexing. Slots 0/1 contain poison.
	userPostGTA(t, m, mem, uar, sq, argWQE(sq, arg, 0, 0xee))
	w := argWQE(sq, arg+3, 2, 0)
	userPostGTA(t, m, mem, uar, sq, w)
	edit := gtaWQE(sq, rtc, 4, false, frame)
	binary.BigEndian.PutUint32(edit[20:], 3<<29)
	binary.BigEndian.PutUint32(edit[32:], 5)
	clear(edit[36:40])
	binary.BigEndian.PutUint32(edit[92:], 2)
	userPostGTA(t, m, mem, uar, sq, edit)
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	forward := func() {
		t.Helper()
		if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
			t.Fatal(err)
		}
	}
	forward()
	if len(link.tx) != 1 {
		t.Fatalf("queued pattern not executed: packets=%d", len(link.tx))
	}
	expected := bytes.Clone(frame)
	clear(expected[26:34])
	binary.BigEndian.PutUint16(expected[24:], 0x27d3)
	binary.BigEndian.PutUint16(expected[40:], 0xf39d)
	if !bytes.Equal(link.tx[0], expected) || !bytes.Equal(frame, original) {
		t.Fatalf("pattern bytes\ngot %x\nwant%x", link.tx[0], expected)
	}
	// Runtime consumes new ARG data without rewriting the STE; COPY controls
	// remain immutable even when argument slot control halves contain poison.
	w = argWQE(sq, arg+3, 6, 0)
	binary.BigEndian.PutUint32(w[76:], 0x01020304)
	binary.BigEndian.PutUint32(w[84:], 0x05060708)
	userPostGTA(t, m, mem, uar, sq, w)
	forward()
	if len(link.tx) != 2 || binary.BigEndian.Uint32(link.tx[1][26:]) != 0x01020304 || binary.BigEndian.Uint32(link.tx[1][30:]) != 0x05060708 {
		t.Fatal("runtime ARG immediates ignored")
	}
	ownerStatus(t, m, 0xa01, stcModify(uid, sid, 5, 0, 6, 0), 16, 6)
	binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 8, true, frame))
	forward()
	if len(link.tx) != 2 {
		t.Fatal("deleted pattern still active")
	}
	mustCommand(t, m, 0xa01, stcModify(uid, sid, 5, 0, 6, 0))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsPattern, pat, 16))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsARG, arg, 16))
}
func TestHWSPatternChecksumMetadataAndAtomicity(t *testing.T) {
	in := firstPattern(t, 0)
	ops := make([][8]byte, 11)
	for i := range ops {
		copy(ops[i][:], in[48+i*8:])
	}
	edit := &patternEdit{pattern: &hwsLeaf{pattern: ops}, argument: &hwsLeaf{argData: make([]byte, 128)}}
	for _, zeroUDP := range []bool{false, true} {
		frame := patternUDP(t)
		if zeroUDP {
			clear(frame[40:42])
		}
		p := flowPacket{frame: frame}
		var match [512]byte
		binary.BigEndian.PutUint32(match[236:], 0x12345678)
		if !p.applyPattern(edit, &match) || binary.BigEndian.Uint32(match[216:]) != 0xc0000201 || binary.BigEndian.Uint32(match[228:]) != 0xc6336402 || binary.BigEndian.Uint32(match[220:]) != 0xea11003c || binary.BigEndian.Uint32(match[236:]) != 0x12345678 {
			t.Fatal("metadata pack")
		}
		if zeroUDP && binary.BigEndian.Uint16(p.frame[40:]) != 0 {
			t.Fatal("zero UDP checksum changed")
		}
	}
	frame := patternUDP(t)
	frame[24] ^= 1
	p := flowPacket{frame: frame}
	var match [512]byte
	if !p.applyPattern(edit, &match) || binary.BigEndian.Uint16(p.frame[24:]) == 0x27d3 {
		t.Fatal("bad checksum silently repaired")
	}
	for _, at := range []int{14, 20, 38} {
		frame := patternUDP(t)
		frame[at] = 0xff
		before := bytes.Clone(frame)
		p := flowPacket{frame: frame}
		match[220] = 0xaa
		if p.applyPattern(edit, &match) || !bytes.Equal(p.frame, before) || match[220] != 0xaa {
			t.Fatal("unsupported packet partially changed")
		}
	}
}
func TestHWSPatternValidationOwnershipAndBounds(t *testing.T) {
	m, _, uid, _, _, sq, _ := devxQueueFixture(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	other := steeringUID(t, m)
	for _, at := range []int{12, 16, 33, 559, 48, 50, 51, 52, 55} {
		bad := firstPattern(t, uid)
		bad[at] = 0xff
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	pat := mustCommand(t, m, 0xa00, firstPattern(t, uid))
	arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 1))
	ownerStatus(t, m, 0xa03, hwsRequest(other, hwsPattern, pat, 16), 16, 3)
	ownerStatus(t, m, 0xa02, hwsRequest(uid, hwsPattern, pat, 16), 560, 2)
	foreignPD := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
	if !m.validPatternBinding(uid, pat, arg, 0, &pd) || m.validPatternBinding(uid, pat, arg, 1, &pd) || m.validPatternBinding(uid, pat, arg, ^uint32(0), &pd) || m.validPatternBinding(other, pat, arg, 0, &pd) || m.validPatternBinding(uid, pat, arg, 0, &foreignPD) {
		t.Fatal("pattern ownership/range")
	}
	for i := 1; i < hwsLeafLimit; i++ {
		mustCommand(t, m, 0xa00, firstPattern(t, uid))
	}
	ownerStatus(t, m, 0xa00, firstPattern(t, uid), 16, 0xf)
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsPattern, pat, 16))
	if mustCommand(t, m, 0xa00, firstPattern(t, uid)) != pat {
		t.Fatal("pattern ID reuse")
	}
	m.resetResources()
	if len(m.hwsLeaves) != 0 {
		t.Fatal("pattern reset leak")
	}
}

func TestHWSPatternQueuedDownstreamMetadata(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	pat := mustCommand(t, m, 0xa00, firstPattern(t, uid))
	arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 1))
	leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	sid := binary.BigEndian.Uint32(leaf.context[32:])
	next := graphTable(t, m, uid, 2, true)
	def := hwsRequest(uid, hwsDefiner, 0, 144)
	def[35] = 61
	def[51], def[50], def[49] = 145, 146, 144
	for _, at := range []int{132, 128, 124} {
		binary.BigEndian.PutUint32(def[at:], 0xffffffff)
	}
	did := mustCommand(t, m, 0xa00, def)
	ri := hwsRequest(uid, hwsRTC, 0, 144)
	copy(ri[16:], leaf.context[:])
	binary.BigEndian.PutUint32(ri[44:], did)
	nr := mustCommand(t, m, 0xa00, ri)
	mustCommand(t, m, 0x93c, rtcBind(uid, next, 0, nr))
	st := stcModify(uid, sid, 5, 0x0e, 6, pat)
	binary.BigEndian.PutUint32(st[52:], arg)
	mustCommand(t, m, 0xa01, st)
	mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x82, 3, next))
	frame := patternUDP(t)
	down := gtaWQE(sq, nr, 0, false, frame)
	clear(down[96:])
	binary.BigEndian.PutUint32(down[116:], 0xc0000201)
	binary.BigEndian.PutUint32(down[112:], 0xc6336402)
	binary.BigEndian.PutUint32(down[108:], 0xea11003c)
	userPostGTA(t, m, mem, uar, sq, down)
	edit := gtaWQE(sq, rtc, 2, false, frame)
	binary.BigEndian.PutUint32(edit[20:], 3<<29)
	binary.BigEndian.PutUint32(edit[24:], 6)
	binary.BigEndian.PutUint32(edit[32:], 5)
	clear(edit[36:40])
	userPostGTA(t, m, mem, uar, sq, edit)
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	forward := func() {
		t.Helper()
		if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
			t.Fatal(err)
		}
	}
	forward()
	if len(link.tx) != 1 {
		t.Fatal("pattern metadata did not match downstream SELECT")
	}
	frame[15] ^= 4
	forward()
	if len(link.tx) != 1 {
		t.Fatal("mismatched metadata escaped downstream table")
	}
}
func TestHWSPatternAddressParserAndTCP(t *testing.T) {
	in := firstPattern(t, 0)
	ops := make([][8]byte, 11)
	for i := range ops {
		copy(ops[i][:], in[48+i*8:])
	}
	args := make([]byte, 128)
	binary.BigEndian.PutUint32(args[76:], 0x01020304)
	binary.BigEndian.PutUint32(args[84:], 0x05060708)
	edit := &patternEdit{pattern: &hwsLeaf{pattern: ops}, argument: &hwsLeaf{argData: args}}
	frame := patternUDP(t)
	frame[23] = 6
	frame[46] = 0x50
	binary.BigEndian.PutUint16(frame[50:], 0x4321)
	p := flowPacket{frame: frame}
	match := packetMatch(frame)
	if !p.applyPattern(edit, &match) || binary.BigEndian.Uint32(match[44:]) != 0x01020304 || binary.BigEndian.Uint32(match[60:]) != 0x05060708 {
		t.Fatal("address parser state stale")
	}
	expected := checksumDelta(checksumDelta(0x4321, 0xc0000201, 0x01020304), 0xc6336402, 0x05060708)
	if binary.BigEndian.Uint16(p.frame[50:]) != expected {
		t.Fatal("TCP pseudoheader delta")
	}
	// Existing structural parser state must not get silently reparsed.
	set(match[:], "fte_match_set_lyr_2_4", "ethertype", 0x86dd)
	if !p.applyPattern(edit, &match) || get(match[:], "fte_match_set_lyr_2_4", "ethertype") != 0x86dd {
		t.Fatal("address SET reparsed unrelated structural state")
	}
}
