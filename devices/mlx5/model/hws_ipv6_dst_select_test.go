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

func ipv6DstDefiner59(t *testing.T, tcp bool) []byte {
	t.Helper()
	name := "testdata/ipv6-dst-definer11-58.bin"
	if tcp {
		name = "testdata/ipv6-dst-definer12-58.bin"
	}
	raw, err := os.ReadFile(name)
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint16(raw[2:], 0)
	return raw
}
func ipv6DstFrame59(tcp bool) []byte {
	frame := tupleFrame58(true, tcp)
	copy(frame[38:54], []byte{0x20, 1, 0x0d, 0xb8, 0x11, 0x22, 0x33, 0x44, 0x55, 0x66, 0x77, 0x88, 0x99, 0xaa, 0xbb, 0xcc})
	return frame
}
func TestHWSIPv6DestinationCapture(t *testing.T) {
	for _, tcp := range []bool{false, true} {
		t.Run(map[bool]string{false: "UDP", true: "TCP"}[tcp], func(t *testing.T) {
			m, mem, link, sq, old, table := offsetFixture(t)
			did := mustCommand(t, m, 0xa00, ipv6DstDefiner59(t, tcp))
			def := m.hwsLeaves[resourceKey{hwsDefiner, did}]
			frame := ipv6DstFrame59(tcp)
			match := packetMatch(frame)
			binary.BigEndian.PutUint32(match[216:], 0xaabbccdd)
			literal := "aabbccdd99aabbcc556677881122334420010db8002800002056780000000000"
			crc := uint32(0x9f4f173a)
			if tcp {
				literal = "aabbccdd99aabbcc556677881122334420010db8002400001056780000000000"
				crc = 0x258ec0b5
			}
			expected, err := hex.DecodeString(literal)
			if err != nil {
				t.Fatal(err)
			}
			tag, selectorErr := m.selectTag(def, match)
			if selectorErr != nil || !bytes.Equal(tag[:32], expected) {
				t.Fatalf("tag %x valid=%v", tag, selectorErr)
			}
			// Independent polynomial bit iteration of the literal tag, byte reversed
			// as required by the device CRC contract.
			if got := hwsTagHash(tag); got != crc {
				t.Fatalf("CRC %08x want%08x", got, crc)
			}
			original := m.hwsLeaves[resourceKey{hwsRTC, old}]
			ri := hwsRequest(0, hwsRTC, 0, 144)
			copy(ri[16:], original.context[:])
			ri[39] = 0
			binary.BigEndian.PutUint32(ri[44:], did)
			rtc := mustCommand(t, m, 0xa00, ri)
			mustCommand(t, m, 0x93c, rtcBind(0, table, 0, rtc))
			stc := binary.BigEndian.Uint32(original.context[32:])
			st := stcModify(0, stc, 5, 5, 6, 0)
			copy(st[48:], []byte{0x30, 0x81, 0, 8, 0, 0x52, 4, 0})
			mustCommand(t, m, 0xa01, st)
			// Captured rule has the same combo and zero operands. Normalize only
			// local queue/RTC IDs, producer counter and local STC slot references.
			w, err := os.ReadFile("testdata/ipv6-dst-wqe-58.bin")
			if err != nil {
				t.Fatal(err)
			}
			binary.BigEndian.PutUint32(w[:4], 0x2c)
			binary.BigEndian.PutUint32(w[4:], sq<<8|8)
			binary.BigEndian.PutUint32(w[12:], rtc)
			binary.BigEndian.PutUint32(w[20:], 3<<29)
			binary.BigEndian.PutUint32(w[24:], 1)
			binary.BigEndian.PutUint32(w[28:], 2)
			binary.BigEndian.PutUint32(w[32:], 5)
			postGTA(t, m, mem, sq, w)
			if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].indexed) != 1 {
				t.Fatal("captured rule rejected")
			}
			var metadata [32]byte
			binary.BigEndian.PutUint32(metadata[8:], 0xaabbccdd)
			packet := switchPacket{frame: frame, metadata: &metadata, registerB: 0x81234567, flowTag: 0x123456}
			if _, err := m.forwardSwitch(packet); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
				t.Fatal("captured rule did not forward")
			}
			p := flowPacket{frame: frame, registerB: packet.registerB, flowTag: packet.flowTag}
			hit, result, end, lookupErr := m.walkPacketFlowResult(table, match, nil, &p)
			if lookupErr != nil {
				t.Fatal(lookupErr)
			}
			if hit == nil || end != flowHit || binary.BigEndian.Uint32(result[232:]) != (crc&255)<<4 || p.registerB != packet.registerB || p.flowTag != packet.flowTag {
				t.Fatal("IPv6 hash copy or metadata mismatch")
			}
			for _, selector := range []byte{67, 72, 73} {
				bad := *def
				clear(bad.context[96:])
				bad.context[35] = selector
				bad.context[116] = 255
				if _, selectorErr := m.selectTag(&bad, match); selectorErr == nil {
					t.Fatalf("unsupported adjacent DW%d", selector)
				}
			}
		})
	}
}
func TestHWSIPv6DestinationBounds(t *testing.T) {
	raw := ipv6DstDefiner59(t, false)
	def := &hwsLeaf{}
	copy(def.context[:], raw[16:])
	m := &Model{}
	cases := []struct {
		name        string
		modify      func([]byte) []byte
		addr, ports bool
	}{
		{"valid", func(b []byte) []byte { return b }, true, true},
		{"emptyPayload", func(b []byte) []byte { binary.BigEndian.PutUint16(b[18:], 0); return b[:54] }, true, false},
		{"padding", func(b []byte) []byte { return append(b, bytes.Repeat([]byte{255}, 32)...) }, true, true},
		{"VLAN", func(b []byte) []byte { return append(append(append([]byte{}, b[:12]...), 0x88, 0xa8, 0, 1), b[12:]...) }, true, true},
		{"truncatedBase", func(b []byte) []byte { return b[:53] }, false, false},
		{"truncatedPayload", func(b []byte) []byte { return b[:len(b)-1] }, false, false},
		{"largePayload", func(b []byte) []byte { binary.BigEndian.PutUint16(b[18:], 65535); return b }, false, false},
		{"extension", func(b []byte) []byte { b[20] = 60; return b }, true, false},
		{"fragment", func(b []byte) []byte { b[20] = 44; return b }, true, false},
		{"IPv4", func(b []byte) []byte { return tupleFrame58(false, false) }, false, true},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			frame := tt.modify(ipv6DstFrame59(false))
			match := packetMatch(frame)
			tag, selectorErr := m.selectTag(def, match)
			if selectorErr != nil || (!allZero(tag[4:20])) != tt.addr || (!allZero(tag[25:27])) != tt.ports {
				t.Fatalf("tag %x valid=%v", tag, selectorErr)
			}
			if tt.addr && !bytes.Equal(tag[4:20], []byte{0x99, 0xaa, 0xbb, 0xcc, 0x55, 0x66, 0x77, 0x88, 0x11, 0x22, 0x33, 0x44, 0x20, 1, 0xd, 0xb8}) {
				t.Fatal("address word order")
			}
			before := packetMatch(ipv6DstFrame59(false))
			binary.BigEndian.PutUint32(before[216:], 0x89abcdef)
			p := flowPacket{frame: frame, registerB: 0xdeadbeef, registerA: 0x12345678, flowTag: 0xabcdef}
			if !p.refresh(&before) || !bytes.Equal(before[:64], match[:64]) || binary.BigEndian.Uint32(before[216:]) != 0x89abcdef || p.registerB != 0xdeadbeef || p.registerA != 0x12345678 || p.flowTag != 0xabcdef {
				t.Fatal("reparse leaked address or damaged metadata")
			}
		})
	}
}
