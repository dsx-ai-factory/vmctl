// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
)

func copyBackReviewTag(frame []byte, tag uint16) []byte {
	if tag == 0 {
		return bytes.Clone(frame)
	}
	out := bytes.Clone(frame[:12])
	out = append(out, byte(tag>>8), byte(tag), 0xa1, 0x23)
	return append(out, frame[12:]...)
}
func TestHWSCopyBackReviewVLANPadding(t *testing.T) {
	for _, tcp := range []bool{false, true} {
		for _, tag := range []uint16{0, 0x8100, 0x88a8} {
			for _, padding := range []int{0, 13} {
				t.Run(fmt.Sprintf("tcp%v/tag%x/pad%d", tcp, tag, padding), func(t *testing.T) {
					frame, match, original := copyBackInput(t, tcp)
					frame = copyBackReviewTag(frame, tag)
					pad := bytes.Repeat([]byte{0xa5}, padding)
					frame = append(frame, pad...)
					before := bytes.Clone(frame)
					metadata := bytes.Clone(match[208:240])
					p := flowPacket{frame: frame}
					if !p.applyPattern(chainReviewPattern(copyBackPattern(t, 0), copyBackArguments()), &match) {
						t.Fatal("copy-back failed")
					}
					expected := copyBackReviewTag(copyBackExpected(t, original), tag)
					expected = append(expected, pad...)
					if !bytes.Equal(p.frame, expected) || !bytes.Equal(frame, before) || !bytes.Equal(match[208:240], metadata) {
						t.Fatal("packet/input/metadata mismatch")
					}
					// Remove the tag only for the independent full IPv6 pseudoheader oracle;
					// its payload length excludes Ethernet padding.
					plain := p.frame
					if tag != 0 {
						plain = append(bytes.Clone(p.frame[:12]), p.frame[16:]...)
					}
					if copyBackTransportChecksum(plain) != 0 {
						t.Fatal("full IPv6 transport checksum invalid")
					}
					ip := 14
					if tag != 0 {
						ip = 18
					}
					if !bytes.Equal(match[32:64], p.frame[ip+8:ip+40]) {
						t.Fatal("parsed addresses stale")
					}
					if !p.refresh(&match) || !bytes.Equal(match[208:240], metadata) || get(match[:], "fte_match_set_lyr_2_4", "ttl_hoplimit") != 64 {
						t.Fatal("reparse corrupted metadata/hop")
					}
				})
			}
		}
	}
}
func TestHWSCopyBackReviewTruncationAtomicity(t *testing.T) {
	for _, tcp := range []bool{false, true} {
		for _, tag := range []uint16{0, 0x8100, 0x88a8} {
			t.Run(fmt.Sprintf("tcp%v/tag%x", tcp, tag), func(t *testing.T) {
				frame, match, _ := copyBackInput(t, tcp)
				frame = copyBackReviewTag(frame, tag)
				// Every prefix below declared transport extent must reject before byte or
				// metadata publication, including cuts inside VLAN/IP/checksum fields.
				for n := 0; n < len(frame); n++ {
					original := bytes.Clone(frame[:n])
					p := flowPacket{frame: original}
					prior := match
					if p.applyPattern(chainReviewPattern(copyBackPattern(t, 0), copyBackArguments()), &match) || match != prior || !bytes.Equal(p.frame, frame[:n]) || !bytes.Equal(original, frame[:n]) || p.owned {
						t.Fatalf("truncation%d changed packet state", n)
					}
				}
				// Declared saved length larger than available bytes also fails atomically.
				original := bytes.Clone(frame)
				p := flowPacket{frame: frame}
				control := binary.BigEndian.Uint32(match[220:224])
				binary.BigEndian.PutUint32(match[220:224], control+1)
				prior := match
				if p.applyPattern(chainReviewPattern(copyBackPattern(t, 0), copyBackArguments()), &match) || match != prior || !bytes.Equal(p.frame, original) || p.owned {
					t.Fatal("oversized saved length changed state")
				}
			})
		}
	}
}
