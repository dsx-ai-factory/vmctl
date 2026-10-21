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

func TestReceiveCQEChecksum(t *testing.T) {
	// Actual router solicitation that produced "hw csum failure" in mlx5e.
	router, err := hex.DecodeString("33330000000262ddba58718686dd6000000000103afffe8000000000000060ddbafffe587186ff020000000000000000000000000002850061b500000000010162ddba587186")
	if err != nil {
		t.Fatal(err)
	}
	extension := bytes.Clone(router)
	extension[20] = 0 // IPv6 hop-by-hop header, followed by the original ICMPv6.
	extension = append(extension[:54], append([]byte{58, 0, 1, 4, 0, 0, 0, 0}, router[54:]...)...)
	binary.BigEndian.PutUint16(extension[18:], uint16(len(extension)-54))
	ipv4 := make([]byte, 14+20+27)
	copy(ipv4, router[:14])
	binary.BigEndian.PutUint16(ipv4[12:], 0x0800)
	ipv4[14], ipv4[22], ipv4[23] = 0x45, 64, 17
	binary.BigEndian.PutUint16(ipv4[16:], uint16(len(ipv4)-14))
	copy(ipv4[26:], []byte{192, 0, 2, 1, 192, 0, 2, 2})
	for i := 34; i < len(ipv4); i++ {
		ipv4[i] = byte(i)
	}
	fragment := bytes.Clone(ipv4)
	binary.BigEndian.PutUint16(fragment[20:], 0x2001)
	damaged := bytes.Clone(router)
	damaged[len(damaged)-1] ^= 0x55
	for name, packet := range map[string][]byte{
		"icmpv6": router, "ipv6-extension": extension, "odd-ipv4": ipv4,
		"ipv4-fragment": fragment, "damaged-checksum": damaged,
	} {
		for _, tags := range []int{0, 1, 2} {
			for _, strip := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/tags=%d/strip=%t", name, tags, strip), func(t *testing.T) {
					frame := bytes.Clone(packet)
					for range tags {
						tagged := make([]byte, len(frame)+4)
						copy(tagged, frame[:12])
						copy(tagged[16:], frame[12:])
						binary.BigEndian.PutUint16(tagged[12:], 0x8100)
						binary.BigEndian.PutUint16(tagged[14:], 123)
						frame = tagged
					}
					// Padding must not contribute, even when its bytes are nonzero.
					frame = append(frame, bytes.Repeat([]byte{0xa5}, 11)...)
					want := bytes.Clone(frame)
					if strip && tags > 0 {
						want = append(want[:12], want[16:]...)
					}
					m, mem, rq, _ := receiveAllocationFixture(t, len(frame), 4)
					if !strip {
						set(rq.context, "rqc", "vsd", 1)
					}
					receiveAllocationCycle(t, m, mem, rq, frame, want)
					cqe := mem.data[0x40000:0x40040]
					// Independent full-packet oracle, without Ethernet/VLAN/pad.
					expected := ^patternReviewChecksum(packet[14:])
					if actual := binary.BigEndian.Uint16(cqe[20:22]); actual != expected {
						t.Fatalf("CQE checksum %#04x, want %#04x", actual, expected)
					}
					if cqe[28]&6 != 0 {
						t.Fatal("raw checksum must not claim IP or transport validation")
					}
				})
			}
		}
	}
}
