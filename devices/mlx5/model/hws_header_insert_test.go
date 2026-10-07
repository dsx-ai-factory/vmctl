// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"os"
	"testing"
)

func insertHeader67(t *testing.T) []byte {
	t.Helper()
	h, err := os.ReadFile("testdata/reformat-header-66.bin")
	if err != nil {
		t.Fatal(err)
	}
	copy(h[:12], []byte{2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13})
	h[15] = 0xab
	binary.BigEndian.PutUint16(h[16:], 0xffff)
	binary.BigEndian.PutUint16(h[18:], 0xffff)
	binary.BigEndian.PutUint16(h[20:], 0x4000)
	h[22] = 64
	binary.BigEndian.PutUint16(h[24:], 0xffff)
	binary.BigEndian.PutUint32(h[26:], 0xac100001)
	binary.BigEndian.PutUint32(h[30:], 0xac100002)
	binary.BigEndian.PutUint16(h[34:], 0xffff)
	binary.BigEndian.PutUint16(h[36:], 4789)
	binary.BigEndian.PutUint16(h[38:], 0xffff)
	binary.BigEndian.PutUint16(h[40:], 0xffff)
	copy(h[46:49], []byte{1, 2, 3})
	return h
}
func insertInner67(v6 bool) []byte {
	b := tupleFrame58(v6, v6)
	if !v6 {
		binary.BigEndian.PutUint32(b[26:], 0xc0000201)
		binary.BigEndian.PutUint32(b[30:], 0xc6336409)
		binary.BigEndian.PutUint16(b[34:], 12345)
		binary.BigEndian.PutUint16(b[36:], 443)
	} else {
		copy(b[22:38], []byte{0x20, 1, 0xd, 0xb8, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1})
		copy(b[38:54], []byte{0x20, 1, 0xd, 0xb8, 0, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 9})
		binary.BigEndian.PutUint16(b[54:], 54321)
		binary.BigEndian.PutUint16(b[56:], 8443)
	}
	return b
}
func insertSTC67(uid uint16, sid, slot, aid uint32) []byte {
	b := stcModify(uid, sid, slot, 0xb, 6, 0)
	b[32] = 2
	copy(b[48:52], []byte{0x48, 0, 0, 25})
	binary.BigEndian.PutUint32(b[52:], aid)
	return b
}
func TestHWSHeaderInsertLiteralVectors(t *testing.T) {
	for _, v6 := range []bool{false, true} {
		frame := insertInner67(v6)
		original := bytes.Clone(frame)
		h := insertHeader67(t)
		want := "02030405060708090a0b0c0d080045a8005e000040004011e1c3ac100001ac100002f09212b5004a00000800000001020300"
		entropy := uint16(0xf092)
		if v6 {
			want = "02030405060708090a0b0c0d080045a80072000040004011e1afac100001ac10000258f912b5005e00000800000001020300"
			entropy = 0x58f9
		}
		expected, err := hex.DecodeString(want)
		if err != nil {
			t.Fatal(err)
		}
		// CRC vectors were independently evaluated with the primary256-entry
		// lookup table, not this implementation's polynomial bit loop.
		if got, ok := encapEntropy(frame); !ok || got != entropy {
			t.Fatalf("entropy%x want%x valid=%v", got, entropy, ok)
		}
		p := flowPacket{frame: frame, registerA: 1, registerB: 2, flowTag: 3}
		match := metadataCopyMatch65(frame)
		before := match
		edit := headerInsertEdit{argument: &hwsLeaf{argData: h}}
		if !p.insertHeader(&edit) || !bytes.Equal(p.frame[:50], expected) || !bytes.Equal(p.frame[50:], original) || !bytes.Equal(frame, original) || patternReviewChecksum(p.frame[14:34]) != 0 {
			t.Fatal("literal encapsulation bytes/checksum")
		}
		if !p.refresh(&match) || !bytes.Equal(match[208:240], before[208:240]) || p.registerA != 1 || p.registerB != 2 || p.flowTag != 3 || !bytes.Equal(match[128:192], before[:64]) {
			t.Fatal("encap reparse lost inner headers/metadata")
		}
		if !bytes.Equal(h, insertHeader67(t)) {
			t.Fatal("ARG template mutated")
		}
	}
}
func TestHWSHeaderInsertAtomicBounds(t *testing.T) {
	for _, mode := range []string{"ARP", "ICMP", "fragment", "reserved", "IPv6extension", "IPtruncated", "UDPshort", "TCPoffset", "outerIPv6", "outerOptions", "outerFragment", "VXLANflags", "VXLANreserved", "ARGextent", "tooLarge"} {
		frame := insertInner67(false)
		h := insertHeader67(t)
		edit := headerInsertEdit{argument: &hwsLeaf{argData: h}}
		switch mode {
		case "ARP":
			binary.BigEndian.PutUint16(frame[12:], 0x806)
		case "ICMP":
			frame[23] = 1
			binary.BigEndian.PutUint16(frame[16:], 27) // Truncated ICMP header.
		case "fragment":
			binary.BigEndian.PutUint16(frame[20:], 0x2000)
		case "reserved":
			binary.BigEndian.PutUint16(frame[20:], 0x8000)
		case "IPv6extension":
			frame = insertInner67(true)
			frame[20] = 60
		case "IPtruncated":
			frame = frame[:len(frame)-1]
		case "UDPshort":
			binary.BigEndian.PutUint16(frame[38:], 7)
		case "TCPoffset":
			frame = insertInner67(true)
			frame[66] = 0x40
		case "outerIPv6":
			h[12] = 0x86
		case "outerOptions":
			h[14] = 0x46
		case "outerFragment":
			h[20] = 0x20
		case "VXLANflags":
			h[42] = 0x88
		case "VXLANreserved":
			h[49] = 1
		case "ARGextent":
			edit.offset = 1
		case "tooLarge":
			frame = append(frame, make([]byte, limits.MaxFrame-49-len(frame))...)
		}
		original := bytes.Clone(frame)
		p := flowPacket{frame: frame, registerA: 1, registerB: 2, flowTag: 3}
		if p.insertHeader(&edit) || !bytes.Equal(p.frame, original) || !bytes.Equal(frame, original) || p.owned || p.registerA != 1 || p.registerB != 2 || p.flowTag != 3 {
			t.Fatalf("%s partial insertion", mode)
		}
	}
	for _, ether := range []uint16{0x8100, 0x88a8} {
		frame := insertInner67(false)
		frame = append(append(append([]byte{}, frame[:12]...), byte(ether>>8), byte(ether), 0, 7), frame[12:]...)
		frame = append(frame, make([]byte, limits.MaxFrame-50-len(frame))...)
		p := flowPacket{frame: frame}
		if !p.insertHeader(&headerInsertEdit{argument: &hwsLeaf{argData: insertHeader67(t)}}) || len(p.frame) != limits.MaxFrame || !bytes.Equal(p.frame[50:], frame) || binary.BigEndian.Uint16(p.frame[34:]) != 0xf092 {
			t.Fatal("VLAN/padding/boundary")
		}
	}
}
func TestHWSHeaderInsertCapabilities(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for _, owner := range []uint16{0, uid} {
		for _, mode := range []uint16{0, 1} {
			in := steeringRequest(owner, 16)
			binary.BigEndian.PutUint16(in[6:], 0x40|mode)
			out := ownerStatus(t, m, 0x100, in, 4112, 0)
			if out[36] != 50 || !allZero(out[37:40]) {
				t.Fatal("insert size or adjacent unsupported capabilities")
			}
		}
	}
	m.switchID = 0
	for _, mode := range []uint16{0, 1} {
		in := make([]byte, 16)
		binary.BigEndian.PutUint16(in[6:], 0x40|mode)
		out := firmware(t, m, 0x100, in, 4112)
		if out[0] == 0 && out[36] != 0 {
			t.Fatal("nonmanager insertion claim")
		}
	}
}
func TestHWSHeaderInsertQueuedARG(t *testing.T) {
	for _, cqFailure := range []bool{false, true} {
		m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
		pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
		arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 2))
		sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
		st := insertSTC67(uid, sid, 5, arg+1)
		mustCommand(t, m, 0xa01, st)
		assertDestroyReference(t, m, 0xa03, hwsRequest(uid, hwsARG, arg, 16))
		other := steeringUID(t, m)
		bad := bytes.Clone(st)
		binary.BigEndian.PutUint16(bad[2:], other)
		ownerStatus(t, m, 0xa01, bad, 16, 3)
		foreignPD := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
		if !m.validHeaderInsertBinding(uid, arg+1, 2, &pd) || m.validHeaderInsertBinding(uid, arg+1, 3, &pd) || m.validHeaderInsertBinding(uid, arg, ^uint32(0), &pd) || m.validHeaderInsertBinding(other, arg, 0, &pd) || m.validHeaderInsertBinding(uid, arg, 0, &foreignPD) {
			t.Fatal("insert ARG bounds/ownership")
		}
		for _, patch := range []struct {
			at    int
			value byte
		}{{48, 0x40}, {48, 0x4c}, {48, 0x4a}, {49, 1}, {50, 1}, {51, 24}, {51, 26}, {56, 1}, {34, 5}} {
			bad := bytes.Clone(st)
			bad[patch.at] = patch.value
			ownerStatus(t, m, 0xa01, bad, 16, 3)
		}
		// Downstream outer fields require the requested reparse after insertion.
		next := graphTable(t, m, uid, 2, false)
		g := steeringRequest(uid, 1024)
		g[16], g[63] = 4, 1
		binary.BigEndian.PutUint32(g[20:], next)
		set(g[64:], "fte_match_set_lyr_2_4", "udp_dport", 65535)
		binary.BigEndian.PutUint32(g[64+60:], 0xffffffff)
		ng := mustCommand(t, m, 0x933, g)
		rule := entryJump(uid, next, ng, 0)
		binary.BigEndian.PutUint32(rule[832:], 0xffff)
		v := section(rule[64:], "flow_context", "match_value")
		set(v, "fte_match_set_lyr_2_4", "udp_dport", 4789)
		binary.BigEndian.PutUint32(v[60:], 0xac100002)
		mustCommand(t, m, 0x936, rule)
		mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x82, 3, next))
		mustCommand(t, m, 0x936, entryJump(0, root, group, target))
		header := insertHeader67(t)
		aw := argWQE(sq, arg+3, 0, 0xa5)
		aw[11] = 0
		copy(aw[64:], header)
		frame := insertInner67(false)
		ew := gtaWQE(sq, rtc, 2, false, frame)
		ew[11] = 0x28
		binary.BigEndian.PutUint32(ew[20:], 3<<29)
		binary.BigEndian.PutUint32(ew[24:], 6)
		binary.BigEndian.PutUint32(ew[32:], 5)
		clear(ew[36:40])
		binary.BigEndian.PutUint32(ew[92:], 2)
		copy(mem.data[0x50000:], aw)
		copy(mem.data[0x50080:], ew)
		binary.BigEndian.PutUint32(mem.data[0x31004:], 4)
		if cqFailure {
			mem.failWrite = 0x4003f
		}
		var db [8]byte
		binary.BigEndian.PutUint32(db[4:], sq<<8|1)
		if err := m.Write(uint64(uar)<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
			t.Fatal(err)
		}
		err := m.HandleEvents()
		if cqFailure {
			if err == nil || len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 0 || !bytes.Equal(m.hwsLeaves[resourceKey{hwsARG, arg}].argData[192:242], header) {
				t.Fatal("fenced insert CQ atomicity")
			}
			mem.failWrite = ^uint64(0)
			resetGTAQueue(t, m, sq)
			binary.BigEndian.PutUint16(ew[1:], 0)
			userPostGTA(t, m, mem, uar, sq, ew)
		} else if err != nil {
			t.Fatal(err)
		}
		packet := switchPacket{frame: frame, registerB: 0xdeadbeef, flowTag: 0xabcdef}
		if _, err := m.forwardSwitch(packet); err != nil {
			t.Fatal(err)
		}
		if len(link.tx) != 1 || len(link.tx[0]) != len(frame)+50 || !bytes.Equal(link.tx[0][50:], frame) || binary.BigEndian.Uint16(link.tx[0][34:]) != 0xf092 {
			t.Fatal("queued insertion did not reparse/forward")
		}
		ownerStatus(t, m, 0xa01, st, 16, 6)
		// A committed ARG update affects the next packet, not already emitted bytes.
		index := uint16(4)
		if cqFailure {
			index = 2
		}
		binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
		update := argWQE(sq, arg+3, index, 0)
		header[0] = 0x22
		copy(update[64:], header)
		userPostGTA(t, m, mem, uar, sq, update)
		if _, err := m.forwardSwitch(packet); err != nil {
			t.Fatal(err)
		}
		if len(link.tx) != 2 || link.tx[0][0] != 2 || link.tx[1][0] != 0x22 {
			t.Fatal("ARG update snapshot")
		}
		binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
		userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, index+2, true, frame))
		mustCommand(t, m, 0xa01, stcModify(uid, sid, 5, 0, 6, 0))
		mustCommand(t, m, 0xa03, hwsRequest(uid, hwsARG, arg, 16))
		if _, err := m.forwardSwitch(packet); err != nil {
			t.Fatal(err)
		}
		if len(link.tx) != 2 {
			t.Fatal("deleted insert still forwarded")
		}
	}
}
func TestHWSHeaderInsertTXRetryAndReparse(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, target, sid, wireSQ, key := txFixture(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 0))
	st := insertSTC67(uid, sid, 5, arg)
	mustCommand(t, m, 0xa01, st)
	header := insertHeader67(t)
	aw := argWQE(sq, arg, 0, 0)
	copy(aw[64:], header)
	userPostGTA(t, m, mem, uar, sq, aw)
	frame := insertInner67(false)
	w := gtaWQE(sq, rtc, 2, false, frame)
	binary.BigEndian.PutUint32(w[20:], 3<<29)
	binary.BigEndian.PutUint32(w[32:], 5)
	clear(w[36:40])
	userPostGTA(t, m, mem, uar, sq, w)
	link.blocked = true
	postTX(t, m, mem, wireSQ, key, 0, frame)
	if len(link.tx) != 0 || m.cqs[2].producer != 0 || len(m.objects[resourceKey{0x904, wireSQ}].pending) != 1 {
		t.Fatal("encap TX backpressure")
	}
	header[0] = 0x66
	aw = argWQE(sq, arg, 4, 0)
	copy(aw[64:], header)
	userPostGTA(t, m, mem, uar, sq, aw)
	link.blocked = false
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || link.tx[0][0] != 2 || len(link.tx[0]) != len(frame)+50 || !bytes.Equal(link.tx[0][50:], frame) {
		t.Fatal("pending TX replayed insertion or reread ARG")
	}
	postTX(t, m, mem, wireSQ, key, 1, frame)
	if len(link.tx) != 2 || link.tx[1][0] != 0x66 || m.cqs[2].producer != 2 {
		t.Fatal("new TX failed updated ARG")
	}
	// Explicit IGNORE retains pre-action parser fields; ALWAYS refreshes them.
	leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	var entry *hwsEntry
	for _, e := range leaf.entries {
		entry = e
	}
	if entry == nil {
		t.Fatal("missing insert entry")
	}
	for _, reparse := range []bool{false, true} {
		entry.flow.reparse = reparse
		input := metadataCopyMatch65(frame)
		p := flowPacket{frame: frame, registerA: 0x12345678, registerB: 0xdeadbeef, flowTag: 0xabcdef}
		_, after, _, lookupErr := m.walkPacketFlowResult(target, input, nil, &p)
		if lookupErr != nil {
			t.Fatal(lookupErr)
		}
		if bytes.Equal(after[:64], input[:64]) == reparse || !bytes.Equal(after[208:240], input[208:240]) || p.registerA != 0x12345678 || p.registerB != 0xdeadbeef || p.flowTag != 0xabcdef {
			t.Fatal("insert reparse policy/metadata")
		}
	}
}
func TestHWSHeaderInsertIPv4Options(t *testing.T) {
	frame := insertInner67(false)
	frame = append(frame[:34], append([]byte{1, 1, 1, 1}, frame[34:]...)...)
	frame[14] = 0x46
	binary.BigEndian.PutUint16(frame[16:], uint16(len(frame)-14))
	entropy, ok := encapEntropy(frame)
	if !ok || entropy != 0xf092 {
		t.Fatal("valid inner IPv4 options tuple")
	}
	p := flowPacket{frame: frame}
	if !p.insertHeader(&headerInsertEdit{argument: &hwsLeaf{argData: insertHeader67(t)}}) || !bytes.Equal(p.frame[50:], frame) {
		t.Fatal("inner options changed")
	}
}
