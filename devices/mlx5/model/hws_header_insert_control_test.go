// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"net/netip"
	"os"
	"testing"
)

func insertControl78(kind string) []byte {
	if kind == "arp" {
		b := make([]byte, 42)
		copy(b[:12], []byte{255, 255, 255, 255, 255, 255, 2, 3, 4, 5, 6, 7})
		binary.BigEndian.PutUint16(b[12:], 0x806)
		copy(b[14:], []byte{0, 1, 8, 0, 6, 4, 0, 1})
		copy(b[22:28], b[6:12])
		copy(b[28:32], []byte{192, 0, 2, 1})
		copy(b[38:42], []byte{192, 0, 2, 9})
		return b
	}
	v6 := kind != "icmp"
	b := insertInner67(v6)
	if !v6 {
		b = b[:42]
		binary.BigEndian.PutUint16(b[16:], 28)
		b[23] = 1
		clear(b[34:])
		b[34] = 8
		binary.BigEndian.PutUint16(b[36:], checksum(b[34:], 0))
		clear(b[24:26])
		binary.BigEndian.PutUint16(b[24:], checksum(b[14:34], 0))
		return b
	}
	n := 8
	if kind == "nd" {
		n = 24
	}
	b = append(b[:54], make([]byte, n)...)
	binary.BigEndian.PutUint16(b[18:], uint16(n))
	b[20] = 58
	b[54] = 128
	if kind == "nd" {
		b[21] = 255
		b[54] = 135
		src := netip.MustParseAddr("fe80::1").As16()
		dst := netip.MustParseAddr("ff02::1:ff00:9").As16()
		copy(b[22:38], src[:])
		copy(b[38:54], dst[:])
		target := netip.MustParseAddr("fe80::9").As16()
		copy(b[62:78], target[:])
	}
	pseudo := append(bytes.Clone(b[22:54]), 0, 0, 0, byte(n), 0, 0, 0, 58)
	pseudo = append(pseudo, b[54:]...)
	binary.BigEndian.PutUint16(b[56:], checksum(pseudo, 0))
	return b
}

func TestHWSHeaderInsertControlQueued(t *testing.T) {
	// Goldens independently evaluated using primary mlx5dr CRC16's 256-entry
	// lookup table on dst16/src16/protocol/zero-ports; ARP has the zero37 tuple.
	for _, tc := range []struct {
		name string
		crc  uint16
	}{{"icmp", 0x5cf3}, {"icmp6", 0x0707}, {"nd", 0x2ff8}, {"arp", 0}, {"live-icmp", 0x9603}} {
		t.Run(tc.name, func(t *testing.T) {
			m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
			pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
			aid := mustCommand(t, m, 0xa00, argRequest(uid, pd, 1))
			sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
			mustCommand(t, m, 0xa01, insertSTC67(uid, sid, 5, aid))
			mustCommand(t, m, 0x936, entryJump(0, root, group, target))
			h := insertHeader67(t)
			aw := argWQE(sq, aid, 0, 0)
			copy(aw[64:], h)
			userPostGTA(t, m, mem, uar, sq, aw)
			frame := insertControl78(tc.name)
			if tc.name == "live-icmp" {
				var err error
				frame, err = os.ReadFile("testdata/header-insert-icmp-live77.bin")
				if err != nil {
					t.Fatal(err)
				}
			}
			before := bytes.Clone(frame)
			ew := gtaWQE(sq, rtc, 2, false, frame)
			binary.BigEndian.PutUint32(ew[20:], 3<<29)
			binary.BigEndian.PutUint32(ew[32:], 5)
			clear(ew[36:40])
			userPostGTA(t, m, mem, uar, sq, ew)
			assertDestroyReference(t, m, 0xa03, hwsRequest(uid, hwsARG, aid, 16))
			if _, err := m.forwardSwitch(switchPacket{frame: frame, registerB: 0x12345678, flowTag: 0x654321}); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 1 {
				t.Fatalf("queued control packet outputs=%d want1", len(link.tx))
			}
			got := link.tx[0]
			if len(got) != 50+len(frame) || !bytes.Equal(got[50:], before) || !bytes.Equal(frame, before) {
				t.Fatal("inner bytes changed")
			}
			if binary.BigEndian.Uint16(got[34:]) != tc.crc || binary.BigEndian.Uint16(got[16:]) != uint16(len(got)-14) || binary.BigEndian.Uint16(got[38:]) != uint16(len(got)-34) || patternReviewChecksum(got[14:34]) != 0 || !allZero(got[40:42]) {
				t.Fatalf("outer fixups/entropy %x", got[:50])
			}
			expected := bytes.Clone(h)
			expected[15] &= 0xfc
			clear(expected[18:20])
			binary.BigEndian.PutUint16(expected[16:], uint16(len(got)-14))
			copy(expected[24:26], got[24:26])
			binary.BigEndian.PutUint16(expected[34:], tc.crc)
			binary.BigEndian.PutUint16(expected[38:], uint16(len(got)-34))
			clear(expected[40:42])
			if !bytes.Equal(got[:50], expected) {
				t.Fatal("unrelated outer bytes changed")
			}
			if !bytes.Equal(m.hwsLeaves[resourceKey{hwsARG, aid}].argData[:50], h) {
				t.Fatal("ARG modified")
			}
		})
	}
}

func TestHWSHeaderInsertControlBounds(t *testing.T) {
	for _, kind := range []string{"icmp", "icmp6", "nd", "arp"} {
		t.Run(kind, func(t *testing.T) {
			frame := insertControl78(kind)
			for _, ether := range []uint16{0x8100, 0x88a8} {
				vlan := append(append(append([]byte{}, frame[:12]...), byte(ether>>8), byte(ether), 0, 7), frame[12:]...)
				vlan = append(vlan, 0, 0, 0, 0)
				p := flowPacket{frame: vlan, registerA: 1, registerB: 2, flowTag: 3}
				if !p.insertHeader(&headerInsertEdit{argument: &hwsLeaf{argData: insertHeader67(t)}}) || !bytes.Equal(p.frame[50:], vlan) || p.registerA != 1 || p.registerB != 2 || p.flowTag != 3 {
					t.Fatal("VLAN/padding/state")
				}
			}
			bads := [][]byte{bytes.Clone(frame[:len(frame)-1])}
			if kind == "arp" {
				for _, at := range []int{15, 17, 18, 19, 21} {
					b := bytes.Clone(frame)
					b[at] = 0xff
					bads = append(bads, b)
				}
			} else {
				b := bytes.Clone(frame)
				if kind == "icmp" {
					binary.BigEndian.PutUint16(b[16:], 27)
				} else {
					binary.BigEndian.PutUint16(b[18:], 7)
				}
				bads = append(bads, b)
				b = bytes.Clone(frame)
				if kind == "icmp" {
					b[23] = 58
				} else {
					b[20] = 1
				}
				bads = append(bads, b)
				b = bytes.Clone(frame)
				if kind == "icmp" {
					b[20] = 0x20
				} else {
					b[20] = 44
				}
				bads = append(bads, b)
			}
			for i, b := range bads {
				before := bytes.Clone(b)
				p := flowPacket{frame: b, registerA: 1, registerB: 2, flowTag: 3}
				if p.insertHeader(&headerInsertEdit{argument: &hwsLeaf{argData: insertHeader67(t)}}) || p.owned || !bytes.Equal(p.frame, before) || p.registerA != 1 || p.registerB != 2 || p.flowTag != 3 {
					t.Fatalf("malformed%d changed packet", i)
				}
			}
		})
	}
}

func TestHWSHeaderInsertARPReply(t *testing.T) {
	frame := insertControl78("arp")
	binary.BigEndian.PutUint16(frame[20:], 2)
	p := flowPacket{frame: frame}
	if !p.insertHeader(&headerInsertEdit{argument: &hwsLeaf{argData: insertHeader67(t)}}) || binary.BigEndian.Uint16(p.frame[34:]) != 0 || !bytes.Equal(p.frame[50:], frame) {
		t.Fatal("ARP reply")
	}
}
