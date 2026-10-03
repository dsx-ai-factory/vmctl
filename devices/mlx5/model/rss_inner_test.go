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

func innerTuple(v6, vlan bool, proto byte, value uint32) []byte {
	f := spiFrame(v6, proto == 51, vlan, value)
	ip := 14
	if vlan {
		ip = 18
	}
	header := 20
	if v6 {
		header = 40
	}
	at := ip + header
	if proto == 6 || proto == 17 {
		if proto == 6 {
			f = append(f, make([]byte, 4)...)
			f[at+12] = 0x50
		} else {
			binary.BigEndian.PutUint16(f[at+4:], 16)
		}
		if v6 {
			f[ip+6] = proto
			binary.BigEndian.PutUint16(f[ip+4:], uint16(len(f)-ip-40))
		} else {
			f[ip+9] = proto
			binary.BigEndian.PutUint16(f[ip+2:], uint16(len(f)-ip))
		}
	}
	return f
}
func vxlanFrame(inner []byte, v6, vlan bool) []byte {
	base := spiFrame(v6, false, vlan, 0)
	ip := 14
	if vlan {
		ip = 18
	}
	h := 20
	if v6 {
		h = 40
	}
	f := append(bytes.Clone(base[:ip+h]), make([]byte, 16)...)
	f = append(f, inner...)
	udp := ip + h
	if v6 {
		f[ip+6] = 17
		binary.BigEndian.PutUint16(f[ip+4:], uint16(len(f)-udp))
	} else {
		f[ip+9] = 17
		binary.BigEndian.PutUint16(f[ip+2:], uint16(len(f)-ip))
	}
	binary.BigEndian.PutUint16(f[udp:], 12345)
	binary.BigEndian.PutUint16(f[udp+2:], 4789)
	binary.BigEndian.PutUint16(f[udp+4:], uint16(len(f)-udp))
	f[udp+8] = 8
	f[udp+12] = 0x12
	return f
}
func innerRSSInput(uid uint16, rid uint32, v6 bool, proto byte) []byte {
	in := rssInput(uid, rid)
	set(in[32:], "tirc", "tunneled_offload_en", 1)
	s := section(in[32:], "tirc", "rx_hash_field_selector_inner")
	fields := uint64(15)
	if proto == 50 || proto == 51 {
		fields = 19
	}
	set(s, "rx_hash_field_select", "selected_fields", fields)
	if v6 {
		set(s, "rx_hash_field_select", "l3_prot_type", 1)
	}
	if proto == 17 {
		set(s, "rx_hash_field_select", "l4_prot_type", 1)
	}
	return in
}
func TestOwnedRSSInnerCaptureAndCommands(t *testing.T) {
	m, _, _, uid, _, _, _, rq, _ := ownedReceiveFixture(t)
	rid, _ := rssTable(t, m, uid, rq)
	in, err := hex.DecodeString("0900000200000000000000000000000000000000000000000000000000000000000000001000000000000000000000000000000000000000000000000000000020000015200000002cc681d15bdbf4f7fca28319db1a3e946b9e38d92c9c03d1ad9944a7d9563d59063c25f3fc1fdc2a00000000000000030000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint16(in[2:], uid)
	set(in[32:], "tirc", "indirect_table", uint64(rid))
	mustCommand(t, m, 0x900, in)
	for _, kernel := range []bool{false, true} {
		u, r := uid, rid
		if kernel {
			u = 0
			m.objects[resourceKey{0x908, 42}] = &nicObject{context: make([]byte, 240)}
			r, _ = rssTable(t, m, u, 42)
		}
		good := innerRSSInput(u, r, true, 50)
		mustCommand(t, m, 0x900, good)
		bad := bytes.Clone(good)
		set(bad[32:], "tirc", "tunneled_offload_en", 0)
		ownerStatus(t, m, 0x900, bad, 16, 3)
		bad = bytes.Clone(good)
		set(section(bad[32:], "tirc", "rx_hash_field_selector_outer"), "rx_hash_field_select", "selected_fields", 3)
		ownerStatus(t, m, 0x900, bad, 16, 3)
		bad = bytes.Clone(good)
		set(section(bad[32:], "tirc", "rx_hash_field_selector_inner"), "rx_hash_field_select", "selected_fields", 31)
		ownerStatus(t, m, 0x900, bad, 16, 3)
		outer := rssInput(u, r)
		set(outer[32:], "tirc", "tunneled_offload_en", 1)
		set(section(outer[32:], "tirc", "rx_hash_field_selector_outer"), "rx_hash_field_select", "selected_fields", 3)
		mustCommand(t, m, 0x900, outer)
	}
}
func TestOwnedRSSInnerQueuedSelection(t *testing.T) {
	for _, outer6 := range []bool{false, true} {
		for _, inner6 := range []bool{false, true} {
			for _, proto := range []byte{6, 17, 50, 51} {
				t.Run(fmt.Sprintf("outer6%v/inner6%v/proto%d", outer6, inner6, proto), func(t *testing.T) {
					m, mem, link, uid, uar, sq, rtc, stc, target, root, group := ownedNICGraph(t)
					_, hp := makeHairpinPair(t, m, uid, 16, 10)
					rid, _ := rssTable(t, m, uid, 1, hp)
					in := innerRSSInput(uid, rid, inner6, proto)
					tid := mustCommand(t, m, 0x900, in)
					mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x81, 3, tid))
					first := vxlanFrame(innerTuple(inner6, true, proto, 0x0aea06e6), outer6, true)
					userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, first))
					mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
					values := []uint32{0x0aea06e6, 0x0aea06ee}
					hashes := []uint32{0x51ccc178, 0x85f6f983}
					if inner6 {
						values[1] = 0x0aea06e7
						hashes = []uint32{0x40207d3d, 0x9f767dc0}
					}
					for i, value := range values {
						frame := vxlanFrame(innerTuple(inner6, true, proto, value), outer6, true)
						if got := rssHash(in[32:], packetMatch(frame)); got != hashes[i] {
							t.Fatalf("inner hash%x want%x", got, hashes[i])
						}
						changed := bytes.Clone(frame)
						changed[30] ^= 0x55
						if got := rssHash(in[32:], packetMatch(changed)); got != hashes[i] {
							t.Fatal("outer address affected inner tuple")
						}
						beforeWire := len(link.tx)
						beforeRQ := m.objects[resourceKey{0x908, 1}].consumer
						link.rx = append(link.rx, frame)
						if err := m.HandleEvents(); err != nil {
							t.Fatal(err)
						}
						if hashes[i]&1 != 0 {
							if len(link.tx) != beforeWire+1 || m.objects[resourceKey{0x908, 1}].consumer != beforeRQ || !bytes.Equal(link.tx[len(link.tx)-1], frame) {
								t.Fatal("inner tuple did not select hairpin")
							}
						} else {
							if len(link.tx) != beforeWire || m.objects[resourceKey{0x908, 1}].consumer != beforeRQ+1 || !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) || !bytes.Equal(mem.data[0x64000:0x64000+len(frame)-6], frame[6:]) {
								t.Fatal("inner tuple did not select DMA")
							}
						}
					}
				})
			}
		}
	}
}
func TestRSSInnerBoundsAndRefresh(t *testing.T) {
	frame := vxlanFrame(innerTuple(false, false, 50, 0xdeadbeef), false, false)
	valid := packetMatch(frame)
	if get(valid[64:], "fte_match_set_misc", "inner_esp_spi") != 0xdeadbeef {
		t.Fatal("inner SPI absent")
	}
	for _, mutate := range []func([]byte){func(f []byte) { f[42] = 0 }, func(f []byte) { f[43] = 1 }, func(f []byte) { f[49] = 1 }, func(f []byte) { binary.BigEndian.PutUint16(f[36:], 6081) }, func(f []byte) { binary.BigEndian.PutUint16(f[38:], 16) }, func(f []byte) { f[20] = 0x20 }, func(f []byte) { binary.BigEndian.PutUint16(f[66:], 24) }} {
		bad := bytes.Clone(frame)
		mutate(bad)
		match := packetMatch(bad)
		if !allZero(match[128:192]) || get(match[64:], "fte_match_set_misc", "inner_esp_spi") != 0 {
			t.Fatal("malformed tunnel produced inner tuple")
		}
	}
	for n := 14; n < len(frame); n++ {
		match := packetMatch(frame[:n])
		if !allZero(match[128:192]) {
			t.Fatal("truncated tunnel produced inner tuple")
		}
	}
	p := flowPacket{frame: ethernetFrame(), registerB: 0x12345678}
	set(valid[64:], "fte_match_set_misc", "source_sqn", 321)
	binary.BigEndian.PutUint32(valid[236:], 0xfedcba98)
	if !p.refresh(&valid) || !allZero(valid[128:192]) || get(valid[64:], "fte_match_set_misc", "inner_esp_spi") != 0 || get(valid[64:], "fte_match_set_misc", "source_sqn") != 321 || binary.BigEndian.Uint32(valid[236:]) != 0xfedcba98 || p.registerB != 0x12345678 {
		t.Fatal("reparse stale inner tuple or metadata clobber")
	}
	nested := vxlanFrame(frame, false, false)
	parsed := packetMatch(nested)
	outer := packetMatchOuter(frame)
	if !bytes.Equal(parsed[128:192], outer[:64]) || get(parsed[64:], "fte_match_set_misc", "inner_esp_spi") != 0 {
		t.Fatal("parser recursed beyond one layer")
	}
}

func TestRSSInnerTransportBoundsAndOuterSelector(t *testing.T) {
	for _, proto := range []byte{6, 17} {
		for _, badSize := range []byte{0, 255} {
			inner := innerTuple(false, false, proto, 0x0aea06e6)
			if proto == 6 {
				inner[34+12] = badSize
			} else {
				binary.BigEndian.PutUint16(inner[34+4:], uint16(badSize))
			}
			parsed := packetMatch(vxlanFrame(inner, false, false))
			if !allZero(parsed[128:192]) {
				t.Fatal("malformed inner transport produced tuple")
			}
		}
	}
	frame := vxlanFrame(innerTuple(true, false, 6, 0x0aea06e6), false, false)
	outer := rssInput(0, 0)
	set(outer[32:], "tirc", "tunneled_offload_en", 1)
	set(section(outer[32:], "tirc", "rx_hash_field_selector_outer"), "rx_hash_field_select", "selected_fields", 3)
	if got := rssHash(outer[32:], packetMatch(frame)); got != 0x323e8fc2 {
		t.Fatalf("outer selector+tunnel flag hash%x", got)
	}
	inner := innerRSSInput(0, 0, true, 6)
	if got := rssHash(inner[32:], packetMatch(ethernetFrame())); got != 0 {
		t.Fatal("absent inner tuple did not hash zero")
	}
	// Both zero-selector paths remain empty tuples regardless of tunnel flag.
	clear(section(inner[32:], "tirc", "rx_hash_field_selector_inner"))
	if rssHash(inner[32:], packetMatch(frame)) != 0 {
		t.Fatal("empty selector")
	}
}
