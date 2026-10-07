// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
)

func securityClassFrame(v6, icmp bool, second bool) []byte {
	value := uint32(0x0aea06e6)
	if second {
		value = 0x0aea06ee
		if v6 {
			value = 0x0aea06e7
		}
	}
	frame := spiFrame(v6, false, false, value)
	if icmp {
		if v6 {
			frame[20] = 58
		} else {
			frame[23] = 1
		}
		if second {
			if v6 {
				copy(frame[22:38], []byte{0x3f, 0xfe, 5, 1, 0, 8, 0, 0, 2, 0x60, 0x97, 0xff, 0xfe, 0x40, 0xef, 0xab})
				copy(frame[38:54], []byte{0xff, 2, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 1})
			} else {
				copy(frame[26:30], []byte{153, 39, 163, 191})
				copy(frame[30:34], []byte{202, 188, 127, 2})
			}
		}
	}
	return frame
}

// Live43 RTC5 security tags select SPI TIRs (outer STC16/19, inner24/27).
// Extended3/BWC0 selects address-only TIRs. Hash expectations are published
// DPDK/82599 vectors, independent of classification or the hash implementation.
func TestHWSSecurityClassificationQueuedRSS(t *testing.T) {
	for _, inner := range []bool{false, true} {
		for _, v6 := range []bool{false, true} {
			for _, icmp := range []bool{false, true} {
				t.Run(fmt.Sprintf("inner%v/v6%v/icmp%v", inner, v6, icmp), func(t *testing.T) {
					m, mem, link, uid, uar, sq, rtc, _ := classificationFixture(t)
					_, hp := makeHairpinPair(t, m, uid, 16, 10)
					rid, _ := rssTable(t, m, uid, 1, hp)
					in := rssInput(uid, rid)
					which := "rx_hash_field_selector_outer"
					if inner {
						which = "rx_hash_field_selector_inner"
						set(in[32:], "tirc", "tunneled_offload_en", 1)
					}
					selector := section(in[32:], "tirc", which)
					fields := uint64(19)
					if icmp {
						fields = 3
					}
					set(selector, "rx_hash_field_select", "selected_fields", fields)
					if v6 {
						set(selector, "rx_hash_field_select", "l3_prot_type", 1)
					}
					tir := mustCommand(t, m, 0x900, in)
					stc := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:36])
					mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x81, 3, tir))
					l3 := byte(0x10)
					if v6 {
						l3 = 0x20
					}
					bwc, ext := byte(12), byte(0)
					if icmp {
						bwc, ext = 0, 0x30
					}
					tag := classTag(l3|bwc, ext, 0, 0)
					if inner {
						tag = classTag(0x18, 0x20, l3|bwc, ext)
					}
					frame := securityClassFrame(v6, icmp, false)
					if inner {
						frame = vxlanFrame(frame, false, true)
					}
					w := gtaWQE(sq, rtc, 0, false, frame)
					copy(w[96:], tag[:])
					userPostGTA(t, m, mem, uar, sq, w)
					hashes := []uint32{0x51ccc178, 0x85f6f983}
					if v6 {
						hashes = []uint32{0x40207d3d, 0x9f767dc0}
					}
					if icmp {
						hashes = []uint32{0x323e8fc2, 0x5d1809c5}
						if v6 {
							hashes = []uint32{0x2cc18cd5, 0x0f0c461c}
						}
					}
					for i := 0; i < 2; i++ {
						frame = securityClassFrame(v6, icmp, i == 1)
						if inner {
							frame = vxlanFrame(frame, false, true)
						}
						if got := rssHash(in[32:], packetMatch(frame)); got != hashes[i] {
							t.Fatalf("hash%x want%x", got, hashes[i])
						}
						beforeWire := len(link.tx)
						beforeRQ := m.objects[resourceKey{0x908, 1}].consumer
						link.rx = append(link.rx, frame)
						if err := m.HandleEvents(); err != nil {
							t.Fatal(err)
						}
						if hashes[i]&1 != 0 {
							if len(link.tx) != beforeWire+1 || m.objects[resourceKey{0x908, 1}].consumer != beforeRQ || !bytes.Equal(link.tx[len(link.tx)-1], frame) {
								t.Fatal("classified security packet did not reach RSS hairpin")
							}
						} else {
							if len(link.tx) != beforeWire || m.objects[resourceKey{0x908, 1}].consumer != beforeRQ+1 || !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) || !bytes.Equal(mem.data[0x64000:0x64000+len(frame)-6], frame[6:]) {
								t.Fatal("classified security packet did not reach registered DMA")
							}
						}
					}
				})
			}
		}
	}
}

func TestHWSICMPInnerBoundsAndFamily(t *testing.T) {
	for _, v6 := range []bool{false, true} {
		frame := securityClassFrame(v6, true, false)
		ip, header := 14, 20
		if v6 {
			header = 40
		}
		for _, n := range []int{0, 7, 8} {
			test := bytes.Clone(frame[:ip+header+n])
			if v6 {
				binary.BigEndian.PutUint16(test[ip+4:], uint16(n))
			} else {
				binary.BigEndian.PutUint16(test[ip+2:], uint16(header+n))
			}
			parsed := packetMatch(vxlanFrame(test, false, false))
			if (n < 8) != allZero(parsed[128:192]) {
				t.Fatalf("ICMP size%d classification", n)
			}
		}
		bad := bytes.Clone(frame)
		if v6 {
			bad[20] = 1
		} else {
			bad[23] = 58
		}
		parsed := packetMatch(vxlanFrame(bad, false, false))
		if !allZero(parsed[128:192]) {
			t.Fatal("inner wrong-family ICMP accepted")
		}
		outer := packetMatchOuter(bad)
		_, b, e := selectHeaderTypes(outer[:64])
		if b != 0 || e != 0 {
			t.Fatal("outer wrong-family ICMP classified")
		}
	}
}
