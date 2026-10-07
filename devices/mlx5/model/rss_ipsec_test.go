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

func spiFrame(v6, ah, vlan bool, spi uint32) []byte {
	ip := 14
	if vlan {
		ip = 18
	}
	header := 20
	if v6 {
		header = 40
	}
	frame := make([]byte, ip+header+16)
	copy(frame, ethernetFrame()[:12])
	ether := uint16(0x800)
	if v6 {
		ether = 0x86dd
	}
	if vlan {
		binary.BigEndian.PutUint16(frame[12:], 0x8100)
		binary.BigEndian.PutUint16(frame[16:], ether)
	} else {
		binary.BigEndian.PutUint16(frame[12:], ether)
	}
	proto := byte(50)
	if ah {
		proto = 51
	}
	if v6 {
		frame[ip] = 0x60
		binary.BigEndian.PutUint16(frame[ip+4:], 16)
		frame[ip+6] = proto
		copy(frame[ip+8:], []byte{0x3f, 0xfe, 0x25, 1, 2, 0, 0x1f, 0xff, 0, 0, 0, 0, 0, 0, 0, 7})
		copy(frame[ip+24:], []byte{0x3f, 0xfe, 0x25, 1, 2, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0, 1})
	} else {
		frame[ip] = 0x45
		binary.BigEndian.PutUint16(frame[ip+2:], 36)
		frame[ip+9] = proto
		copy(frame[ip+12:], []byte{66, 9, 149, 187})
		copy(frame[ip+16:], []byte{161, 142, 100, 80})
	}
	at := ip + header
	if ah {
		frame[at+1] = 2
		at += 4
	}
	binary.BigEndian.PutUint32(frame[at:], spi)
	return frame
}
func spiValue(frame []byte) uint32 {
	m := packetMatch(frame)
	return get32(m[64:], "fte_match_set_misc", "outer_esp_spi")
}
func TestOwnedRSSSPICapture(t *testing.T) {
	m, _, _, uid, _, _, _, rq, _ := ownedReceiveFixture(t)
	rid, _ := rssTable(t, m, uid, rq)
	in, err := hex.DecodeString("0900000200000000000000000000000000000000000000000000000000000000000000001000000000000000000000000000000000000000000000000000000000000015200000002cc681d15bdbf4f7fca28319db1a3e946b9e38d92c9c03d1ad9944a7d9563d59063c25f3fc1fdc2a00000013000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint16(in[2:], uid)
	set(in[32:], "tirc", "indirect_table", uint64(rid))
	mustCommand(t, m, 0x900, in)
	for _, fields := range []uint64{0x17, 0x1b, 0x1f, 0x20} {
		bad := bytes.Clone(in)
		set(section(bad[32:], "tirc", "rx_hash_field_selector_outer"), "rx_hash_field_select", "selected_fields", fields)
		ownerStatus(t, m, 0x900, bad, 16, 3)
	}
	bad := bytes.Clone(in)
	set(section(bad[32:], "tirc", "rx_hash_field_selector_outer"), "rx_hash_field_select", "l4_prot_type", 1)
	ownerStatus(t, m, 0x900, bad, 16, 3)
}
func TestOwnedRSSSPIQueuedSelection(t *testing.T) {
	for _, v6 := range []bool{false, true} {
		for _, ah := range []bool{false, true} {
			for _, vlan := range []bool{false, true} {
				t.Run(fmt.Sprintf("v6=%v/AH=%v/VLAN=%v", v6, ah, vlan), func(t *testing.T) {
					m, mem, link, uid, uar, sq, rtc, stc, target, root, group := ownedNICGraph(t)
					_, hp := makeHairpinPair(t, m, uid, 16, 10)
					rid, _ := rssTable(t, m, uid, 1, hp)
					in := rssInput(uid, rid)
					sel := section(in[32:], "tirc", "rx_hash_field_selector_outer")
					set(sel, "rx_hash_field_select", "selected_fields", 0x13)
					if v6 {
						set(sel, "rx_hash_field_select", "l3_prot_type", 1)
					}
					tid := mustCommand(t, m, 0x900, in)
					mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x81, 3, tid))
					first := spiFrame(v6, ah, vlan, 0x0aea06e6)
					userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, first))
					mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
					spis := []uint32{0x0aea06e6, 0x0aea06ee}
					hashes := []uint32{0x51ccc178, 0x85f6f983}
					if v6 {
						spis[1] = 0x0aea06e7
						hashes = []uint32{0x40207d3d, 0x9f767dc0}
					}
					// First expected hash is the independent published DPDK/82599 port
					// vector: concatenated ports2794/1766 equal network SPI0x0aea06e6.
					// Second is that vector XOR its single changed key-window contribution.
					for i, spi := range spis {
						frame := spiFrame(v6, ah, vlan, spi)
						if got := spiValue(frame); got != spi {
							t.Fatalf("SPI %x want%x", got, spi)
						}
						if got := rssHash(in[32:], packetMatch(frame)); got != hashes[i] {
							t.Fatalf("hash %x want%x", got, hashes[i])
						}
						beforeWire := len(link.tx)
						beforeRQ := m.objects[resourceKey{0x908, 1}].consumer
						link.rx = append(link.rx, frame)
						if err := m.HandleEvents(); err != nil {
							t.Fatal(err)
						}
						if hashes[i]&1 != 0 {
							if len(link.tx) != beforeWire+1 || m.objects[resourceKey{0x908, 1}].consumer != beforeRQ || !bytes.Equal(link.tx[len(link.tx)-1], frame) {
								t.Fatal("SPI did not select hairpin")
							}
						} else {
							if len(link.tx) != beforeWire || m.objects[resourceKey{0x908, 1}].consumer != beforeRQ+1 || !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) || !bytes.Equal(mem.data[0x64000:0x64000+len(frame)-6], frame[6:]) {
								t.Fatal("SPI did not select translated receive")
							}
						}
					}
				})
			}
		}
	}
}
func TestRSSSPIBoundsAndReparse(t *testing.T) {
	for _, v6 := range []bool{false, true} {
		for _, ah := range []bool{false, true} {
			for _, spi := range []uint32{0, 0x80000001, 0xffffffff} {
				frame := spiFrame(v6, ah, false, spi)
				if got := spiValue(frame); got != spi {
					t.Fatalf("scalar SPI %x want%x", got, spi)
				}
			}
			frame := spiFrame(v6, ah, false, 0xdeadbeef)
			for n := 14; n < len(frame)-16+8; n++ {
				if spiValue(frame[:n]) != 0 {
					t.Fatal("truncated SPI parsed")
				}
			}
			bad := bytes.Clone(frame)
			if v6 {
				binary.BigEndian.PutUint16(bad[18:], 4)
			} else {
				binary.BigEndian.PutUint16(bad[16:], 24)
			}
			if spiValue(bad) != 0 {
				t.Fatal("read SPI from Ethernet padding")
			}
			bad = bytes.Clone(frame)
			if v6 {
				bad[20] = 44
			} else {
				bad[20] = 0x20
			}
			if spiValue(bad) != 0 {
				t.Fatal("fragment/extension parsed as direct SPI")
			}
			if ah {
				bad = bytes.Clone(frame)
				at := 34
				if v6 {
					at = 54
				}
				bad[at+1] = 0xff
				if spiValue(bad) != 0 {
					t.Fatal("oversized AH parsed")
				}
				bad[at+1] = 0
				if spiValue(bad) != 0 {
					t.Fatal("undersized AH parsed")
				}
			}
			match := packetMatch(frame)
			set(match[64:], "fte_match_set_misc", "source_sqn", 123)
			binary.BigEndian.PutUint32(match[236:], 0xaabbccdd)
			p := flowPacket{frame: bytes.Clone(frame), registerB: 0xfedcba98}
			if v6 {
				p.frame[20] = 6
			} else {
				p.frame[23] = 6
			}
			if !p.refresh(&match) || get(match[64:], "fte_match_set_misc", "outer_esp_spi") != 0 || get(match[64:], "fte_match_set_misc", "source_sqn") != 123 || binary.BigEndian.Uint32(match[236:]) != 0xaabbccdd || p.registerB != 0xfedcba98 {
				t.Fatal("reparse did not clear SPI while preserving metadata")
			}
		}
	}
	bad := spiFrame(false, false, false, 1)
	bad[14] = 0x44
	if spiValue(bad) != 0 {
		t.Fatal("invalid IHL")
	}
	bad[14] = 0x4f
	if spiValue(bad) != 0 {
		t.Fatal("IHL exceeds IP length")
	}
}

func TestRSSSPIKernelRejectsOverlongTuple(t *testing.T) {
	m, _ := sfManager(t)
	m.objects[resourceKey{0x908, 42}] = &nicObject{context: make([]byte, 240)}
	rid, _ := rssTable(t, m, 0, 42)
	in := rssInput(0, rid)
	sel := section(in[32:], "tirc", "rx_hash_field_selector_outer")
	set(sel, "rx_hash_field_select", "l3_prot_type", 1)
	set(sel, "rx_hash_field_select", "selected_fields", 0x13)
	mustCommand(t, m, 0x900, in)
	for _, fields := range []uint64{0x17, 0x1b, 0x1f} {
		set(sel, "rx_hash_field_select", "selected_fields", fields)
		ownerStatus(t, m, 0x900, in, 16, 3)
	}
	set(sel, "rx_hash_field_select", "selected_fields", 0x13)
	set(sel, "rx_hash_field_select", "l4_prot_type", 1)
	ownerStatus(t, m, 0x900, in, 16, 3)
}
