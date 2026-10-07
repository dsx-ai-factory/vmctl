// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/hex"
	"fmt"
	"testing"
)

// UID2, RTC97, definer35 captured from official HBN after tenant allocation.
func TestCapturedTenantIPSelectors(t *testing.T) {
	raw, err := hex.DecodeString("000000000000000000000000000000000000003d0000000000000000000000004108010000009493000000000000000025393a3b08090c2400000000000000000000000000000000000000000000000000000000000000000000000000000000ffff000000ffffffffffffffffffffffffffffffffffffff101f10ffffffffff")
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 128 {
		t.Fatalf("descriptor length=%d", len(raw))
	}
	def := &hwsLeaf{owner: 2}
	copy(def.context[:], raw)
	m, _ := sfManager(t)
	for _, family := range []uint64{4, 6} {
		for _, traffic := range []byte{0, 3, 0xa8, 0xab, 0xff} {
			for _, ttl := range []byte{0, 1, 64, 255} {
				t.Run(fmt.Sprintf("ipv%d/tos%d/ttl%d", family, traffic, ttl), func(t *testing.T) {
					frame := make([]byte, 14+40+8)
					if family == 4 {
						frame[12], frame[13] = 8, 0
						frame[14], frame[15], frame[16], frame[17] = 0x45, traffic, 0, 28
						frame[22], frame[23] = ttl, 17
					} else {
						frame[12], frame[13] = 0x86, 0xdd
						frame[14], frame[15] = 0x60|traffic>>4, traffic<<4
						frame[19], frame[20], frame[21] = 8, 17, ttl
					}
					tag, err := m.selectTag(def, packetMatch(frame))
					if err != nil {
						t.Fatal(err)
					}
					if tag[29] != traffic || tag[30] != ttl || tag[31] != 17 {
						t.Fatalf("selected IP bytes=%x want=%02x%02x11", tag[29:32], traffic, ttl)
					}
				})
			}
		}
	}
	// Non-IP packets must not inherit stale IP fields.
	var match [512]byte
	set(match[:], "fte_match_set_lyr_2_4", "ip_dscp", 63)
	set(match[:], "fte_match_set_lyr_2_4", "ip_ecn", 3)
	set(match[:], "fte_match_set_lyr_2_4", "ttl_hoplimit", 255)
	tag, err := m.selectTag(def, match)
	if err != nil {
		t.Fatal(err)
	}
	if tag[29] != 0 || tag[30] != 0 || tag[31] != 0 {
		t.Fatalf("non-IP key=%x", tag[29:32])
	}
}
