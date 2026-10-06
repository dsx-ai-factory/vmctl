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

// Eight operations captured from stock DOCA HBN during host1 -> host2 iperf.
func TestHWSRoutingPatternCaptured(t *testing.T) {
	raw, err := hex.DecodeString("10520c1400000000105600000000000010540018000000001005001000000000100400000000000010020010000000001001000000000000100a000800000000")
	if err != nil {
		t.Fatal(err)
	}
	m, _, _, uid, _, _, _, _, _, _ := userEntryFixture(t)
	in := hwsRequest(uid, hwsPattern, 0, 560)
	in[32] = 8
	copy(in[48:], raw)
	id := mustCommand(t, m, 0xa00, in)
	args := make([]byte, 64)
	values := []uint32{0x12345, 0xabcdef01, 0x654321, 0x0002, 0x02000002, 0x8135, 0x02000002, 62}
	for i, v := range values {
		binary.BigEndian.PutUint32(args[i*8+4:], v)
	}
	edit := &patternEdit{pattern: m.hwsLeaves[resourceKey{hwsPattern, id}], argument: &hwsLeaf{argData: args}}
	for _, proto := range []byte{6, 17, 1} {
		t.Run(fmt.Sprint(proto), func(t *testing.T) {
			frame := patternUDP(t)
			frame[23] = proto
			if proto == 6 {
				frame[46] = 0x50
			}
			original := bytes.Clone(frame)
			p := flowPacket{frame: frame}
			var match [512]byte
			binary.BigEndian.PutUint32(match[232:], 0xabc)
			binary.BigEndian.PutUint32(match[224:], 0xff000000)
			if !p.applyPattern(edit, &match) {
				t.Fatal("routing pattern rejected packet")
			}
			if !bytes.Equal(p.frame[:12], []byte{2, 0, 0, 2, 0, 2, 2, 0, 0, 2, 0x81, 0x35}) || p.frame[22] != 62 {
				t.Fatalf("bad routed headers: %x", p.frame[:34])
			}
			if !bytes.Equal(p.frame[34:], original[34:]) {
				t.Fatal("TTL/MAC edits changed transport bytes")
			}
			wantChecksum := checksumDelta(binary.BigEndian.Uint16(original[24:]), uint32(64)<<8|uint32(proto), uint32(62)<<8|uint32(proto))
			if binary.BigEndian.Uint16(p.frame[24:]) != wantChecksum {
				t.Fatal("IPv4 checksum not adjusted")
			}
			if binary.BigEndian.Uint32(match[232:]) != 0x12345abc || binary.BigEndian.Uint32(match[224:]) != 0xff654321 || binary.BigEndian.Uint32(match[216:]) != 0xabcdef01 {
				t.Fatal("metadata SET corrupt")
			}
			if get(match[:], "fte_match_set_lyr_2_4", "ttl_hoplimit") != 62 || get(match[:], "fte_match_set_lyr_2_4", "smac_47_16") != 0x02000002 || get(match[:], "fte_match_set_lyr_2_4", "dmac_15_0") != 2 {
				t.Fatal("parsed header fields stale")
			}
			if !bytes.Equal(frame, original) {
				t.Fatal("modified borrowed packet")
			}
		})
	}
}

func TestHWSRoutingPatternBounds(t *testing.T) {
	for _, a := range [][8]byte{{0x10, 0xa, 1, 8}, {0x10, 2, 1, 16}, {0x10, 5, 0, 17}, {0x10, 0x52, 20, 20}, {0x10, 0x54, 0, 0, 0, 0, 0, 1}, {0x30, 1, 0, 0, 0, 0x54, 0, 0}} {
		if validPatternOp(a) {
			t.Fatalf("accepted invalid operation %x", a)
		}
	}
	edit := &patternEdit{pattern: &hwsLeaf{pattern: [][8]byte{{0x10, 0x52, 0, 0}, {0x10, 1, 0, 0}, {0x10, 0xa, 0, 8}}}, argument: &hwsLeaf{argData: make([]byte, 24)}}
	for _, frame := range [][]byte{make([]byte, 5), ethernetFrame(), append([]byte(nil), patternUDP(t)[:30]...)} {
		original := bytes.Clone(frame)
		p := flowPacket{frame: frame}
		var match [512]byte
		match[232] = 42
		before := match
		if p.applyPattern(edit, &match) {
			t.Fatal("accepted malformed IPv4 packet")
		}
		if match != before || !bytes.Equal(frame, original) || !bytes.Equal(p.frame, original) {
			t.Fatal("failed edit changed packet or metadata")
		}
	}
}
