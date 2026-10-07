// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
)

func chainReviewPattern(in, args []byte) *patternEdit {
	ops := make([][8]byte, int(in[32]))
	for i := range ops {
		copy(ops[i][:], in[48+i*8:56+i*8])
	}
	return &patternEdit{pattern: &hwsLeaf{pattern: ops}, argument: &hwsLeaf{argData: args}}
}

// These are intermediate NAT64 stages: length/hop/address copy-back has not
// run, so the final frame is deliberately not a valid translated IPv6 packet.
func TestHWSNAT64ChainReview(t *testing.T) {
	for _, proto := range []byte{17, 6} {
		for _, tag := range []uint16{0, 0x8100, 0x88a8} {
			for _, padding := range []int{0, 13} {
				t.Run(fmt.Sprintf("protocol%d/tag%x/pad%d", proto, tag, padding), func(t *testing.T) {
					plain := patternUDP(t)
					if proto == 6 {
						plain[23] = 6
						plain[46] = 0x50
					}
					patternReviewRepair(plain)
					if patternReviewChecksum(plain[14:34]) != 0 || patternReviewTransport(plain) != 0 {
						t.Fatal("invalid starting checksum")
					}
					// Independent full-frame oracle for the save-stage address changes.
					saved := bytes.Clone(plain)
					clear(saved[26:34])
					patternReviewRepair(saved)
					inherited := bytes.Clone(saved[34:])
					ip := 14
					frame := bytes.Clone(plain)
					savedFrame := bytes.Clone(saved)
					if tag != 0 {
						wrap := func(f []byte) []byte {
							r := bytes.Clone(f[:12])
							r = append(r, byte(tag>>8), byte(tag), 0xa1, 0x23)
							return append(r, f[12:]...)
						}
						frame, savedFrame = wrap(frame), wrap(savedFrame)
						ip = 18
					}
					pad := bytes.Repeat([]byte{0xa5}, padding)
					frame = append(frame, pad...)
					savedFrame = append(savedFrame, pad...)
					original := bytes.Clone(frame)
					p := flowPacket{frame: frame}
					match := packetMatch(frame)
					binary.BigEndian.PutUint32(match[236:], 0x12345678)
					if !p.applyPattern(chainReviewPattern(firstPattern(t, 0), make([]byte, 128)), &match) {
						t.Fatal("save stage failed")
					}
					if !bytes.Equal(p.frame, savedFrame) || !bytes.Equal(frame, original) {
						t.Fatal("save bytes/checksums or input ownership")
					}
					control := uint32(0xea00003c) | uint32(proto)<<16
					if binary.BigEndian.Uint32(match[216:]) != 0xc0000201 || binary.BigEndian.Uint32(match[228:]) != 0xc6336402 || binary.BigEndian.Uint32(match[220:]) != control || binary.BigEndian.Uint32(match[236:]) != 0x12345678 {
						t.Fatal("saved metadata")
					}
					metadata := bytes.Clone(match[192 : 224+32])
					if !p.applyPattern(chainReviewPattern(replacementPattern(0), replacementArgs()), &match) {
						t.Fatal("replace failed")
					}
					// Literal expected header, independent of the implementation's ARG loop.
					header := []byte{0x60, 0, 0, 0, 0, 0, 1, 0, 0, 0x64, 0xff, 0x9b, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0x64, 0xff, 0x9b, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0}
					expected := bytes.Clone(savedFrame[:ip])
					binary.BigEndian.PutUint16(expected[ip-2:], 0x86dd)
					expected = append(expected, header...)
					expected = append(expected, inherited...)
					expected = append(expected, pad...)
					if !bytes.Equal(p.frame, expected) || !bytes.Equal(match[192:256], metadata) {
						t.Fatal("replace changed inherited checksum/payload/metadata")
					}
					if !p.refresh(&match) {
						t.Fatal("replace reparse failed")
					}
					if get(match[:], "fte_match_set_lyr_2_4", "ip_protocol") != 1 || !bytes.Equal(match[192:256], metadata) {
						t.Fatal("replacement parser or metadata")
					}
					beforeMatch := match
					// Poison ARG confirms COPY uses immutable pattern and packet metadata.
					if !p.applyPattern(chainReviewPattern(protocolPattern(0), bytes.Repeat([]byte{0xee}, 64)), &match) {
						t.Fatal("protocol failed")
					}
					expected[ip+6] = proto
					if !bytes.Equal(p.frame, expected) || match != beforeMatch || !bytes.Equal(frame, original) {
						t.Fatal("protocol changed unrelated state")
					}
					if !p.refresh(&match) {
						t.Fatal("protocol reparse failed")
					}
					if get(match[:], "fte_match_set_lyr_2_4", "ip_protocol") != uint64(proto) || !bytes.Equal(match[192:256], metadata) {
						t.Fatal("protocol parser or metadata")
					}
					if !bytes.Equal(p.frame[ip+40:ip+40+len(inherited)], inherited) || !bytes.Equal(p.frame[len(p.frame)-padding:], pad) {
						t.Fatal("transport or Ethernet padding changed")
					}
					if binary.BigEndian.Uint16(p.frame[ip+4:ip+6]) != 0 || p.frame[ip+7] != 0 {
						t.Fatal("intermediate header unexpectedly finalized")
					}
				})
			}
		}
	}
}
