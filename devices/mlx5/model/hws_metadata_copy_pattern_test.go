// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
)

func metadataCopyInput65(t *testing.T, uid uint16) []byte {
	t.Helper()
	b, err := os.ReadFile("testdata/metadata-copy-pattern-64.bin")
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint16(b[2:], uid)
	return b
}
func metadataCopyMatch65(frame []byte) [512]byte {
	match := packetMatch(frame)
	for i := 208; i < 240; i += 4 {
		binary.BigEndian.PutUint32(match[i:], uint32(i)*0x01010101)
	}
	binary.BigEndian.PutUint32(match[224:], 0xab123456)
	binary.BigEndian.PutUint32(match[220:], 0x8765cdef)
	binary.BigEndian.PutUint32(match[228:], 0x0a000002)
	binary.BigEndian.PutUint32(match[212:], 0x0a000001)
	return match
}
func metadataCopyEdit65() *patternEdit {
	return &patternEdit{pattern: &hwsLeaf{pattern: metadataCopyOps}, argument: &hwsLeaf{argData: bytes.Repeat([]byte{0xa5}, 64)}}
}
func metadataCopyExpected65(frame []byte, match [512]byte) []byte {
	expected := bytes.Clone(frame)
	expected[0], expected[1], expected[2] = 0xcd, 0xef, 0xab
	binary.BigEndian.PutUint32(expected[26:], binary.BigEndian.Uint32(match[212:]))
	binary.BigEndian.PutUint32(expected[30:], binary.BigEndian.Uint32(match[228:]))
	patternReviewRepair(expected)
	return expected
}
func TestHWSMetadataCopyPatternChecksums(t *testing.T) {
	for _, tcp := range []bool{false, true} {
		frame := patternUDP(t)
		if tcp {
			frame[23] = 6
			frame[46] = 0x50
			patternReviewRepair(frame)
		}
		original := bytes.Clone(frame)
		match := metadataCopyMatch65(frame)
		before := match
		p := flowPacket{frame: frame, registerA: 0x12345678, registerB: 0xdeadbeef, flowTag: 0xabcdef}
		if !p.applyPattern(metadataCopyEdit65(), &match) {
			t.Fatal("valid metadata copy rejected")
		}
		if !bytes.Equal(p.frame, metadataCopyExpected65(frame, before)) || !bytes.Equal(frame, original) || !bytes.Equal(match[208:240], before[208:240]) || p.registerA != 0x12345678 || p.registerB != 0xdeadbeef || p.flowTag != 0xabcdef {
			t.Fatal("frame/metadata preservation")
		}
		parsed := packetMatch(p.frame)
		if !bytes.Equal(match[:64], parsed[:64]) || patternReviewChecksum(p.frame[14:34]) != 0 || patternReviewTransport(p.frame) != 0 {
			t.Fatal("parser/checksum mismatch")
		}
		// Bad checksums retain their error; address edits must not silently repair.
		frame[24] ^= 1
		cs := 40
		if tcp {
			cs = 50
		}
		frame[cs] ^= 2
		oldIP, oldL4 := patternReviewChecksum(frame[14:34]), patternReviewTransport(frame)
		match = metadataCopyMatch65(frame)
		p = flowPacket{frame: frame}
		if !p.applyPattern(metadataCopyEdit65(), &match) || patternReviewChecksum(p.frame[14:34]) != oldIP || patternReviewTransport(p.frame) != oldL4 {
			t.Fatal("bad checksum repaired or changed error")
		}
	}
	frame := patternUDP(t)
	clear(frame[40:42])
	match := metadataCopyMatch65(frame)
	p := flowPacket{frame: frame}
	if !p.applyPattern(metadataCopyEdit65(), &match) || binary.BigEndian.Uint16(p.frame[40:]) != 0 {
		t.Fatal("UDP omitted checksum changed")
	}
	// Find a destination producing the Internet checksum's encoded zero using
	// only the independent full checksum oracle.
	frame = patternUDP(t)
	match = metadataCopyMatch65(frame)
	found := false
	for low := uint32(0); low < 65536; low++ {
		trial := bytes.Clone(frame)
		binary.BigEndian.PutUint32(trial[26:], 0x0a000001)
		binary.BigEndian.PutUint32(trial[30:], 0x0a000000|low)
		clear(trial[40:42])
		if patternReviewTransport(trial) == 0 {
			binary.BigEndian.PutUint32(match[228:], 0x0a000000|low)
			found = true
			break
		}
	}
	p = flowPacket{frame: frame}
	if !found || !p.applyPattern(metadataCopyEdit65(), &match) || binary.BigEndian.Uint16(p.frame[40:]) != 0xffff || patternReviewTransport(p.frame) != 0 {
		t.Fatal("UDP calculated zero not encodedffff")
	}
}
func TestHWSMetadataCopyPatternAtomicShapes(t *testing.T) {
	for _, mode := range []string{"short", "IPv6", "options", "MF", "offset", "reserved", "IPLength", "UDPShort", "UDPLength", "ICMP", "TCPShort", "TCPHeader", "ARGextent"} {
		frame := patternUDP(t)
		edit := metadataCopyEdit65()
		switch mode {
		case "short":
			frame = frame[:13]
		case "IPv6":
			binary.BigEndian.PutUint16(frame[12:], 0x86dd)
		case "options":
			frame[14] = 0x46
		case "MF":
			binary.BigEndian.PutUint16(frame[20:], 0x2000)
		case "offset":
			binary.BigEndian.PutUint16(frame[20:], 1)
		case "reserved":
			binary.BigEndian.PutUint16(frame[20:], 0x8000)
		case "IPLength":
			binary.BigEndian.PutUint16(frame[16:], 61)
		case "UDPShort":
			binary.BigEndian.PutUint16(frame[16:], 24)
		case "UDPLength":
			binary.BigEndian.PutUint16(frame[38:], 8)
		case "ICMP":
			frame[23] = 1
		case "TCPShort":
			frame[23] = 6
			binary.BigEndian.PutUint16(frame[16:], 24)
		case "TCPHeader":
			frame[23] = 6
			frame[46] = 0x40
		case "ARGextent":
			edit.offset = 40
		}
		original := bytes.Clone(frame)
		match := metadataCopyMatch65(frame)
		before := match
		p := flowPacket{frame: frame, registerA: 1, registerB: 2, flowTag: 3}
		if p.applyPattern(edit, &match) || !bytes.Equal(frame, original) || !bytes.Equal(p.frame, original) || match != before || p.owned || p.registerA != 1 || p.registerB != 2 || p.flowTag != 3 {
			t.Fatalf("%s partially mutated", mode)
		}
	}
	for _, ether := range []uint16{0x8100, 0x88a8} {
		frame := patternUDP(t)
		match := metadataCopyMatch65(frame)
		expected := metadataCopyExpected65(frame, match)
		addTag := func(b []byte) []byte {
			out := append([]byte{}, b[:12]...)
			out = append(out, byte(ether>>8), byte(ether), 0, 7)
			out = append(out, b[12:]...)
			return append(out, 0x12, 0x34, 0x56)
		}
		frame, expected = addTag(frame), addTag(expected)
		match = metadataCopyMatch65(frame)
		p := flowPacket{frame: frame}
		if !p.applyPattern(metadataCopyEdit65(), &match) || !bytes.Equal(p.frame, expected) {
			t.Fatal("VLAN/padding not preserved")
		}
	}
}
func TestHWSMetadataCopyPatternSequence(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := metadataCopyInput65(t, uid)
	mustCommand(t, m, 0xa00, in)
	for remove := 0; remove < 4; remove++ {
		bad := bytes.Clone(in)
		bad[32] = 3
		copy(bad[48+remove*8:], in[56+remove*8:80])
		clear(bad[72:])
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	for i := 0; i < 4; i++ {
		bad := bytes.Clone(in)
		bad[32] = 1
		copy(bad[48:56], in[48+i*8:56+i*8])
		clear(bad[56:])
		ownerStatus(t, m, 0xa00, bad, 16, 3)
		bad = bytes.Clone(in)
		bad[48+i*8+2] ^= 1
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	bad := bytes.Clone(in)
	copy(bad[48:56], in[56:64])
	copy(bad[56:64], in[48:56])
	ownerStatus(t, m, 0xa00, bad, 16, 3)
	bad = bytes.Clone(in)
	bad[32] = 5
	bad[80] = 0x60
	ownerStatus(t, m, 0xa00, bad, 16, 3)
	if patternFieldWidth(0x54) != 0 || patternFieldWidth(0x57) != 0 {
		t.Fatal("generic register patterns expanded")
	}
}
func TestHWSMetadataCopyPatternQueued(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	pat := mustCommand(t, m, 0xa00, metadataCopyInput65(t, uid))
	arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 1))
	sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
	st := stcModify(uid, sid, 5, 0x0e, 6, pat)
	binary.BigEndian.PutUint32(st[52:], arg)
	mustCommand(t, m, 0xa01, st)
	other := steeringUID(t, m)
	bad := bytes.Clone(st)
	binary.BigEndian.PutUint16(bad[2:], other)
	ownerStatus(t, m, 0xa01, bad, 16, 3)
	assertDestroyReference(t, m, 0xa03, hwsRequest(uid, hwsPattern, pat, 16))
	assertDestroyReference(t, m, 0xa03, hwsRequest(uid, hwsARG, arg, 16))
	if !m.validPatternBinding(uid, pat, arg, 1, &pd) || m.validPatternBinding(uid, pat, arg, 2, &pd) || m.validPatternBinding(uid, pat, arg, ^uint32(0), &pd) || m.validPatternBinding(other, pat, arg, 0, &pd) {
		t.Fatal("COPY ARG binding extent/owner")
	}
	foreignPD := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
	if m.validPatternBinding(uid, pat, arg, 0, &foreignPD) {
		t.Fatal("COPY ARG PD mismatch")
	}
	frame := patternUDP(t)
	original := bytes.Clone(frame)
	input := metadataCopyMatch65(frame)
	expected := metadataCopyExpected65(frame, input)
	next := graphTable(t, m, uid, 2, false)
	g := steeringRequest(uid, 1024)
	g[16], g[63] = 4, 1
	binary.BigEndian.PutUint32(g[20:], next)
	set(g[64:], "fte_match_set_lyr_2_4", "dmac_47_16", 0xffffffff)
	set(g[64:], "fte_match_set_lyr_2_4", "dmac_15_0", 0xffff)
	binary.BigEndian.PutUint32(g[64+44:], 0xffffffff)
	binary.BigEndian.PutUint32(g[64+60:], 0xffffffff)
	ng := mustCommand(t, m, 0x933, g)
	rule := entryJump(uid, next, ng, 0)
	binary.BigEndian.PutUint32(rule[832:], 0xffff)
	expectedMatch := packetMatch(expected)
	copy(section(rule[64:], "flow_context", "match_value"), expectedMatch[:])
	mustCommand(t, m, 0x936, rule)
	mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x82, 3, next))
	// Real queued ARG write contains poison, proving COPY values come from the
	// registers while the nonzero DW7 offset still obeys normal binding bounds.
	userPostGTA(t, m, mem, uar, sq, argWQE(sq, arg+1, 0, 0xa5))
	w := gtaWQE(sq, rtc, 2, false, frame)
	binary.BigEndian.PutUint32(w[20:], 3<<29)
	binary.BigEndian.PutUint32(w[24:], 6)
	binary.BigEndian.PutUint32(w[32:], 5)
	clear(w[36:40])
	binary.BigEndian.PutUint32(w[92:], 1)
	copy(mem.data[0x50080:], w)
	binary.BigEndian.PutUint32(mem.data[0x31004:], 4)
	mem.failWrite = 0x4007f
	var db [8]byte
	binary.BigEndian.PutUint32(db[4:], sq<<8|1)
	if err := m.Write(uint64(uar)<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleEvents(); err == nil {
		t.Fatal("COPY pattern CQ fault hidden")
	}
	if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 0 {
		t.Fatal("CQ fault installed COPY pattern")
	}
	mem.failWrite = ^uint64(0)
	resetGTAQueue(t, m, sq)
	binary.BigEndian.PutUint16(w[1:], 0)
	userPostGTA(t, m, mem, uar, sq, w)
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	var metadata [32]byte
	copy(metadata[:], input[208:240])
	packet := switchPacket{frame: frame, metadata: &metadata, registerB: 0xdeadbeef, flowTag: 0xabcdef}
	if _, err := m.forwardSwitch(packet); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], expected) || !bytes.Equal(frame, original) {
		t.Fatal("queued COPY did not drive downstream DMAC/IP match")
	}
	// All four COPY operations ignore ARG data, even after a committed update.
	ownerStatus(t, m, 0xa01, stcModify(uid, sid, 5, 0, 6, 0), 16, 6)
	binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
	userPostGTA(t, m, mem, uar, sq, argWQE(sq, arg+1, 2, 0x5a))
	if _, err := m.forwardSwitch(packet); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 2 || !bytes.Equal(link.tx[1], expected) {
		t.Fatal("ARG poison altered COPY")
	}
	binary.BigEndian.PutUint32(metadata[20:], 0x0a000003) // C2 changes only DIP; downstream must miss.
	if _, err := m.forwardSwitch(packet); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 2 {
		t.Fatal("updated metadata ignored")
	}
	binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, true, frame))
	binary.BigEndian.PutUint32(metadata[20:], 0x0a000002)
	if _, err := m.forwardSwitch(packet); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 2 {
		t.Fatal("deleted COPY pattern forwarded")
	}
	mustCommand(t, m, 0xa01, stcModify(uid, sid, 5, 0, 6, 0))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsPattern, pat, 16))
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsARG, arg, 16))
}
