// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"os"
	"testing"
)

func tupleFrame58(v6, tcp bool) []byte {
	ip, l4 := 14, 34
	if v6 {
		l4 = 54
	}
	frame := make([]byte, l4+24)
	copy(frame, ethernetFrame()[:12])
	proto := byte(17)
	if tcp {
		proto = 6
	}
	if v6 {
		binary.BigEndian.PutUint16(frame[12:], 0x86dd)
		frame[ip] = 0x60
		binary.BigEndian.PutUint16(frame[ip+4:], 24)
		frame[ip+6] = proto
		copy(frame[ip+8:], []byte{0x20, 1, 0xdb, 8})
		copy(frame[ip+24:], []byte{0x20, 1, 0xdb, 8})
		copy(frame[ip+20:], []byte{0xc0, 0, 2, 1})
		copy(frame[ip+36:], []byte{0xc6, 0x33, 0x64, 2})
	} else {
		binary.BigEndian.PutUint16(frame[12:], 0x800)
		frame[ip] = 0x45
		binary.BigEndian.PutUint16(frame[ip+2:], 44)
		frame[ip+9] = proto
		copy(frame[ip+12:], []byte{0xc0, 0, 2, 1})
		copy(frame[ip+16:], []byte{0xc6, 0x33, 0x64, 2})
	}
	binary.BigEndian.PutUint16(frame[l4:], 0x1234)
	binary.BigEndian.PutUint16(frame[l4+2:], 0x5678)
	if tcp {
		frame[l4+12] = 0x50
	} else {
		binary.BigEndian.PutUint16(frame[l4+4:], 24)
	}
	return frame
}
func tupleDefiner58(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/hash-definer-56.bin")
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint16(raw[2:], 0)
	return raw
}
func TestHWSTupleCapturedTagAndQueue(t *testing.T) {
	m, mem, link, sq, old, table := offsetFixture(t)
	d := mustCommand(t, m, 0xa00, tupleDefiner58(t))
	leaf := m.hwsLeaves[resourceKey{hwsDefiner, d}]
	frame := tupleFrame58(false, false)
	match := packetMatch(frame)
	binary.BigEndian.PutUint32(match[216:], 0xaabbccdd)
	tag, selectorErr := m.selectTag(leaf, match)
	raw, err := hex.DecodeString("aabbccddc6336402c00002011234567820000000001800000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	if selectorErr != nil || !bytes.Equal(tag[:32], raw) {
		t.Fatalf("captured tag %x valid=%v", tag, selectorErr)
	}
	// Independent reflected-polynomial bit iteration over the literal tag gives
	// CRC d0d318da in the hardware byte order (not Go's standard CRC32 seed).
	if got := hwsTagHash(tag); got != 0xd0d318da {
		t.Fatalf("CRC %08x", got)
	}
	original := m.hwsLeaves[resourceKey{hwsRTC, old}]
	ri := hwsRequest(0, hwsRTC, 0, 144)
	copy(ri[16:], original.context[:])
	ri[39] = 0
	binary.BigEndian.PutUint32(ri[44:], d)
	rtc := mustCommand(t, m, 0xa00, ri)
	mustCommand(t, m, 0x93c, rtcBind(0, table, 0, rtc))
	// Queue the exact captured SELECT with the hash-copy action from slice57.
	stc := binary.BigEndian.Uint32(original.context[32:])
	st := stcModify(0, stc, 5, 5, 6, 0)
	copy(st[48:], []byte{0x30, 0x81, 0, 8, 0, 0x52, 4, 0})
	mustCommand(t, m, 0xa01, st)
	w := offsetWQE(sq, rtc, 0, 0, false)
	binary.BigEndian.PutUint32(w[20:], 3<<29)
	binary.BigEndian.PutUint32(w[32:], 5)
	clear(w[36:40])
	postGTA(t, m, mem, sq, w)
	if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].indexed) != 1 {
		t.Fatal("captured definer not queued")
	}
	var metadata [32]byte
	binary.BigEndian.PutUint32(metadata[8:], 0xaabbccdd)
	packet := switchPacket{frame: frame, metadata: &metadata, registerB: 0x98765432, flowTag: 0xabcdef}
	if _, err := m.forwardSwitch(packet); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("captured SELECT did not forward")
	}
	p := flowPacket{frame: frame, registerB: packet.registerB, flowTag: packet.flowTag}
	hit, result, end, lookupErr := m.walkPacketFlowResult(table, match, nil, &p)
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	if hit == nil || end != flowHit || binary.BigEndian.Uint32(result[232:]) != 0xda0 || p.registerB != packet.registerB || p.flowTag != packet.flowTag {
		t.Fatal("captured tuple hash copy lost state")
	}
	// Adjacent parser fields are still unsupported even though these exact
	// port/address words are supported.
	for _, selector := range []byte{23, 25, 63, 66} {
		bad := *leaf
		clear(bad.context[96:])
		bad.context[35] = selector
		bad.context[116] = 0xff
		if _, selectorErr := m.selectTag(&bad, match); selectorErr == nil {
			t.Fatalf("neighbor DW%d accepted", selector)
		}
	}
}

func TestHWSTupleParserBounds(t *testing.T) {
	m := &Model{}
	raw := tupleDefiner58(t)
	def := &hwsLeaf{}
	copy(def.context[:], raw[16:])
	for _, v6 := range []bool{false, true} {
		for _, tcp := range []bool{false, true} {
			frame := tupleFrame58(v6, tcp)
			tag, selectorErr := m.selectTag(def, packetMatch(frame))
			if selectorErr != nil || !bytes.Equal(tag[12:16], []byte{0x12, 0x34, 0x56, 0x78}) {
				t.Fatal("valid ports missing")
			}
			if v6 && !allZero(tag[4:12]) {
				t.Fatal("IPv6 aliased IPv4 selectors")
			}
		}
	}
	tests := []struct {
		name             string
		mutate           func([]byte) []byte
		addresses, ports bool
	}{
		{"valid", func(b []byte) []byte { return b }, true, true},
		{"padding", func(b []byte) []byte { return append(b, bytes.Repeat([]byte{0xff}, 32)...) }, true, true},
		{"shortUDP", func(b []byte) []byte { binary.BigEndian.PutUint16(b[38:], 8); return b }, true, true},
		{"IHL4", func(b []byte) []byte { b[14] = 0x44; return b }, false, false},
		{"IHL15", func(b []byte) []byte { b[14] = 0x4f; return b }, false, false},
		{"totalUnderHeader", func(b []byte) []byte { binary.BigEndian.PutUint16(b[16:], 19); return b }, false, false},
		{"totalBeyondFrame", func(b []byte) []byte { binary.BigEndian.PutUint16(b[16:], 45); return b }, false, false},
		{"paddingNotUDP", func(b []byte) []byte { binary.BigEndian.PutUint16(b[16:], 24); return b }, true, false},
		{"UDPTooShort", func(b []byte) []byte { binary.BigEndian.PutUint16(b[38:], 7); return b }, true, false},
		{"UDPTooLong", func(b []byte) []byte { binary.BigEndian.PutUint16(b[38:], 25); return b }, true, false},
		{"firstFragment", func(b []byte) []byte { binary.BigEndian.PutUint16(b[20:], 0x2000); return b }, true, false},
		{"laterFragment", func(b []byte) []byte { binary.BigEndian.PutUint16(b[20:], 1); return b }, true, false},
		{"options", func(b []byte) []byte {
			b = append(b[:34], append([]byte{1, 1, 1, 1}, b[34:]...)...)
			b[14] = 0x46
			binary.BigEndian.PutUint16(b[16:], 48)
			return b
		}, true, true},
		{"VLAN", func(b []byte) []byte { return append(append(append([]byte{}, b[:12]...), 0x81, 0, 0, 1), b[12:]...) }, true, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			frame := tt.mutate(tupleFrame58(false, false))
			parsed := packetMatch(frame)
			tag, selectorErr := m.selectTag(def, parsed)
			if selectorErr != nil {
				t.Fatal("selector rejected")
			}
			if (!allZero(tag[4:12])) != tt.addresses || (!allZero(tag[12:16])) != tt.ports {
				t.Fatalf("tag %x", tag)
			}
			// Reparse must clear old valid fields when the edited header becomes bad,
			// without clearing metadata or typed runtime state.
			before := packetMatch(tupleFrame58(false, false))
			binary.BigEndian.PutUint32(before[232:], 0xdeadbeef)
			p := flowPacket{frame: frame, registerB: 0xabcdef01, flowTag: 0x123456}
			if !p.refresh(&before) || !bytes.Equal(before[:64], parsed[:64]) || binary.BigEndian.Uint32(before[232:]) != 0xdeadbeef || p.registerB != 0xabcdef01 || p.flowTag != 0x123456 {
				t.Fatal("reparse state mismatch")
			}
		})
	}

	for _, mutation := range []string{"zeroPayload", "truncatedPayload", "shortUDP", "longUDP"} {
		frame := tupleFrame58(true, false)
		switch mutation {
		case "zeroPayload":
			binary.BigEndian.PutUint16(frame[18:], 0)
		case "truncatedPayload":
			binary.BigEndian.PutUint16(frame[18:], 25)
		case "shortUDP":
			binary.BigEndian.PutUint16(frame[58:], 7)
		case "longUDP":
			binary.BigEndian.PutUint16(frame[58:], 25)
		}
		tag, selectorErr := m.selectTag(def, packetMatch(frame))
		if selectorErr != nil || !allZero(tag[4:16]) {
			t.Fatalf("IPv6 %s leaked tuple %x", mutation, tag)
		}
	}
	for _, v6 := range []bool{false, true} {
		for _, bad := range []string{"short", "offsetLow", "offsetHigh", "extension"} {
			frame := tupleFrame58(v6, true)
			l4 := 34
			if v6 {
				l4 = 54
			}
			switch bad {
			case "short":
				if v6 {
					binary.BigEndian.PutUint16(frame[18:], 4)
				} else {
					binary.BigEndian.PutUint16(frame[16:], 24)
				}
			case "offsetLow":
				frame[l4+12] = 0x40
			case "offsetHigh":
				frame[l4+12] = 0xf0
			case "extension":
				if v6 {
					frame[20] = 60
				} else {
					frame[23] = 60
				}
			}
			tag, selectorErr := m.selectTag(def, packetMatch(frame))
			if selectorErr != nil || !allZero(tag[12:16]) {
				t.Fatalf("v6=%v %s invalid ports %x", v6, bad, tag)
			}
		}
	}
}
