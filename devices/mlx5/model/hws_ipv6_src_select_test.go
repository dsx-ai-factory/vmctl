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

func ipv6SrcDefiner61(t *testing.T) []byte {
	t.Helper()
	raw, err := os.ReadFile("testdata/ipv6-src-definer14-59.bin")
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint16(raw[2:], 0)
	return raw
}
func ipv6SrcFrame61() []byte {
	b := ipv6DstFrame59(false)
	copy(b[22:38], []byte{0x20, 1, 0x0d, 0xb8, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12})
	return b
}
func TestHWSIPv6SourceHashComposition(t *testing.T) {
	// These literal tags and full CRCs are independent polynomial-iteration
	// vectors. The second tag explicitly contains the first lookup's CRC in C5.
	cases := []struct {
		name, first, second string
		hash1, hash2        uint32
	}{
		{"base", "aabbccdd090a0b0c050607080102030420010db8002800002012340000000000", "dcae1e1f99aabbcc556677881122334420010db8002800002056780000000000", 0xdcae1e1f, 0x42876386},
		{"source", "aabbccdd090a0b0d050607080102030420010db8002800002012340000000000", "d23e95ba99aabbcc556677881122334420010db8002800002056780000000000", 0xd23e95ba, 0x2655c99e},
		{"destination", "aabbccdd090a0b0c050607080102030420010db8002800002012340000000000", "dcae1e1f99aabbcd556677881122334420010db8002800002056780000000000", 0xdcae1e1f, 0x4c17e823},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			m, mem, link, sq, old, table := offsetFixture(t)
			sourceDef := mustCommand(t, m, 0xa00, ipv6SrcDefiner61(t))
			destDef := mustCommand(t, m, 0xa00, ipv6DstDefiner59(t, false))
			frame := ipv6SrcFrame61()
			if tt.name == "source" {
				frame[37] = 13
			}
			if tt.name == "destination" {
				frame[53] = 205
			}
			match := packetMatch(frame)
			binary.BigEndian.PutUint32(match[216:], 0xaabbccdd)
			for i, id := range []uint32{sourceDef, destDef} {
				literal, want := tt.first, tt.hash1
				if i == 1 {
					literal, want = tt.second, tt.hash2
					binary.BigEndian.PutUint32(match[216:], tt.hash1)
				}
				expected, err := hex.DecodeString(literal)
				if err != nil {
					t.Fatal(err)
				}
				tag, selectorErr := m.selectTag(m.hwsLeaves[resourceKey{hwsDefiner, id}], match)
				if selectorErr != nil || !bytes.Equal(tag[:32], expected) || hwsTagHash(tag) != want {
					t.Fatalf("stage%d tag%x valid=%v hash%x", i, tag, selectorErr, hwsTagHash(tag))
				}
			}
			original := m.hwsLeaves[resourceKey{hwsRTC, old}]
			stc := binary.BigEndian.Uint32(original.context[32:])
			ri := hwsRequest(0, hwsRTC, 0, 144)
			copy(ri[16:], original.context[:])
			ri[39] = 0
			binary.BigEndian.PutUint32(ri[44:], sourceDef)
			first := mustCommand(t, m, 0xa00, ri)
			mustCommand(t, m, 0x93c, rtcBind(0, table, 0, first))
			binary.BigEndian.PutUint32(ri[44:], destDef)
			binary.BigEndian.PutUint32(ri[56:], 1)
			second := mustCommand(t, m, 0xa00, ri)
			middle := graphTable(t, m, 0, 1, true)
			mustCommand(t, m, 0x93c, rtcBind(0, middle, 0, second))
			terminal := graphTable(t, m, 0, 2, false)
			gr := steeringRequest(0, 1024)
			gr[16], gr[63] = 4, 8
			binary.BigEndian.PutUint32(gr[20:], terminal)
			binary.BigEndian.PutUint32(gr[64+216:], 0xffffffff)
			binary.BigEndian.PutUint32(gr[64+232:], 0xffffffff)
			group := mustCommand(t, m, 0x933, gr)
			wantedC1 := (uint32(0x89abcdef) &^ 0xff0) | ((tt.hash2 & 255) << 4)
			rule := entryJump(0, terminal, group, 0)
			binary.BigEndian.PutUint32(rule[832:], 0xffff)
			value := section(rule[64:], "flow_context", "match_value")
			binary.BigEndian.PutUint32(value[216:], tt.hash1)
			binary.BigEndian.PutUint32(value[232:], wantedC1)
			mustCommand(t, m, 0x936, rule)
			// Separate STC slots retain distinct full-width and low-byte copies.
			for _, cfg := range []struct {
				slot   uint32
				action []byte
			}{{5, []byte{0x30, 0x81, 0, 0, 0, 0x56, 0, 0}}, {3, []byte{0x30, 0x81, 0, 8, 0, 0x52, 4, 0}}} {
				st := stcModify(0, stc, cfg.slot, 5, 6, 0)
				copy(st[48:], cfg.action)
				mustCommand(t, m, 0xa01, st)
			}
			mustCommand(t, m, 0xa01, stcModify(0, stc, 6, 0x82, 3, middle))
			mustCommand(t, m, 0xa01, stcModify(0, stc, 7, 0x82, 3, terminal))
			for i, rtc := range []uint32{first, second} {
				w := offsetWQE(sq, rtc, uint16(i*2), 0, false)
				binary.BigEndian.PutUint32(w[20:], 3<<29)
				binary.BigEndian.PutUint32(w[24:], uint32(6+i))
				binary.BigEndian.PutUint32(w[32:], 5)
				if i == 1 {
					binary.BigEndian.PutUint32(w[32:], 3)
				}
				clear(w[36:40])
				postGTA(t, m, mem, sq, w)
			}
			var metadata [32]byte
			binary.BigEndian.PutUint32(metadata[8:], 0xaabbccdd)
			binary.BigEndian.PutUint32(metadata[24:], 0x89abcdef)
			packet := switchPacket{frame: frame, metadata: &metadata, registerB: 0x81234567, flowTag: 0xabcdef}
			if _, err := m.forwardSwitch(packet); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
				t.Fatal("two-stage hash composition did not match terminal C5/C1")
			}
			p := flowPacket{frame: frame, registerB: packet.registerB, flowTag: packet.flowTag}
			hit, result, end, lookupErr := m.walkPacketFlowResult(table, switchMatch(packet), nil, &p)
			if lookupErr != nil {
				t.Fatal(lookupErr)
			}
			if hit == nil || end != flowHit || binary.BigEndian.Uint32(result[216:]) != tt.hash1 || binary.BigEndian.Uint32(result[232:]) != wantedC1 || p.registerB != packet.registerB || p.flowTag != packet.flowTag {
				t.Fatal("composed hash metadata mismatch")
			}
		})
	}
}
func TestHWSIPv6SourceBounds(t *testing.T) {
	raw := ipv6SrcDefiner61(t)
	def := &hwsLeaf{}
	copy(def.context[:], raw[16:])
	m := &Model{}
	for _, mode := range []string{"valid", "IPv4", "empty", "truncated", "extension", "VLAN"} {
		t.Run(mode, func(t *testing.T) {
			frame := ipv6SrcFrame61()
			valid := true
			switch mode {
			case "IPv4":
				frame = tupleFrame58(false, false)
				valid = false
			case "empty":
				binary.BigEndian.PutUint16(frame[18:], 0)
				frame = frame[:54]
			case "truncated":
				frame = frame[:len(frame)-1]
				valid = false
			case "extension":
				frame[20] = 60
			case "VLAN":
				frame = append(append(append([]byte{}, frame[:12]...), 0x81, 0, 0, 1), frame[12:]...)
			}
			parsed := packetMatch(frame)
			tag, selectorErr := m.selectTag(def, parsed)
			expected := []byte{9, 10, 11, 12, 5, 6, 7, 8, 1, 2, 3, 4, 0x20, 1, 0x0d, 0xb8}
			if selectorErr != nil || valid && !bytes.Equal(tag[4:20], expected) || !valid && !allZero(tag[4:20]) {
				t.Fatalf("source tag%x valid=%v", tag, selectorErr)
			}
			before := packetMatch(ipv6SrcFrame61())
			binary.BigEndian.PutUint32(before[216:], 0x12345678)
			p := flowPacket{frame: frame, registerB: 0xdeadbeef, flowTag: 0xabcdef}
			if !p.refresh(&before) || !bytes.Equal(before[:64], parsed[:64]) || binary.BigEndian.Uint32(before[216:]) != 0x12345678 || p.registerB != 0xdeadbeef || p.flowTag != 0xabcdef {
				t.Fatal("source reparse state mismatch")
			}
			for _, selector := range []byte{75, 80} {
				bad := *def
				clear(bad.context[96:])
				bad.context[35] = selector
				bad.context[116] = 255
				if _, selectorErr := m.selectTag(&bad, parsed); selectorErr == nil {
					t.Fatalf("adjacent DW%d accepted", selector)
				}
			}
		})
	}
}
