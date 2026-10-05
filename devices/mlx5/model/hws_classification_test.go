// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func classificationDefiner(t *testing.T, uid uint16) []byte {
	t.Helper()
	in, err := hex.DecodeString("0a000002000000180000000000000000000000000000000000000000000000000000003d000000000000000000000000070603020000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000f0000000003c0000f0000000003c00000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint16(in[2:], uid)
	return in
}
func classificationFixture(t *testing.T) (*Model, *memory, *testLink, uint16, uint32, uint32, uint32, uint32) {
	t.Helper()
	m, mem, link, uid, pd, _, _, _, tir := ownedReceiveFixture(t)
	sq := uint32(1)
	uar := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "uar_page")
	rtc := rtcRequest(t, m, uid, 0)
	binary.BigEndian.PutUint32(rtc[32:], pd)
	did := mustCommand(t, m, 0xa00, classificationDefiner(t, uid))
	binary.BigEndian.PutUint32(rtc[44:], did)
	si := hwsRequest(uid, hwsSTC, 0, 144)
	si[12] = 3
	sid := mustCommand(t, m, 0xa00, si)
	binary.BigEndian.PutUint32(rtc[48:], sid)
	for i, pos := range []byte{0, 3, 5, 6, 7} {
		a := byte(0)
		dest := uint32(0)
		if i == 1 {
			a = 0x81
			dest = tir
		}
		mustCommand(t, m, 0xa01, stcModify(uid, sid, uint32(i), a, pos, dest))
	}
	id := mustCommand(t, m, 0xa00, rtc)
	table := steeringRequest(uid, 64)
	table[25], table[26] = 1, 0x80
	target := mustCommand(t, m, 0x930, table)
	bind := rtcBind(uid, target, id, 0)
	bind[16] = 0
	mustCommand(t, m, 0x93c, bind)
	root := m.rootTable
	group := m.tables[root].entries[0].group
	del := make([]byte, 64)
	binary.BigEndian.PutUint32(del[20:], root)
	mustCommand(t, m, 0x938, del)
	mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
	return m, mem, link, uid, uar, sq, id, did
}
func classTag(outerL3BWC, outerExt, innerL3BWC, innerExt byte) [44]byte {
	var tag [44]byte
	tag[8], tag[13], tag[16], tag[21] = innerExt, innerL3BWC, outerExt, outerL3BWC
	return tag
}
func TestHWSClassificationQueuedCapturedDefiner(t *testing.T) {
	frag := innerTuple(false, false, 6, 0x0aea06e6)
	frag[20] = 0x20
	icmp := innerTuple(false, false, 6, 0)
	icmp[23] = 1
	icmp6 := innerTuple(true, false, 6, 0)
	icmp6[20] = 58
	unknown := innerTuple(false, false, 6, 0)
	unknown[23] = 99
	cases := []struct {
		name  string
		frame []byte
		tag   [44]byte
	}{
		{"ipv4tcp", innerTuple(false, false, 6, 0x0aea06e6), classTag(0x14, 0x10, 0, 0)},
		{"ipv6tcp", innerTuple(true, false, 6, 0x0aea06e6), classTag(0x24, 0x10, 0, 0)},
		{"ipv4udp-vlan", innerTuple(false, true, 17, 0x0aea06e6), classTag(0x18, 0x20, 0, 0)},
		{"ipv6udp", innerTuple(true, false, 17, 0x0aea06e6), classTag(0x28, 0x20, 0, 0)},
		{"icmp", icmp, classTag(0x10, 0x30, 0, 0)}, {"icmp6", icmp6, classTag(0x20, 0x30, 0, 0)},
		{"esp", spiFrame(false, false, false, 7), classTag(0x1c, 0, 0, 0)},
		{"ah", spiFrame(true, true, false, 7), classTag(0x20, 0, 0, 0)},
		{"unknown-l4", unknown, classTag(0x10, 0, 0, 0)}, {"fragment", frag, classTag(0x10, 0, 0, 0)},
		{"nonip", ethernetFrame(), classTag(0, 0, 0, 0)},
		{"inner6tcp", vxlanFrame(innerTuple(true, true, 6, 0x0aea06e6), false, true), classTag(0x18, 0x20, 0x24, 0x10)},
		{"inner4udp", vxlanFrame(innerTuple(false, false, 17, 0x0aea06e6), true, false), classTag(0x28, 0x20, 0x18, 0x20)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, mem, link, _, uar, sq, rtc, did := classificationFixture(t)
			parsed := packetMatch(tc.frame)
			set(parsed[64:], "fte_match_set_misc", "source_sqn", 99)
			binary.BigEndian.PutUint32(parsed[236:], 0xdeadbeef)
			before := parsed
			got, selectorErr := m.selectTag(m.hwsLeaves[resourceKey{hwsDefiner, did}], parsed)
			if selectorErr != nil || got != tc.tag || parsed != before {
				t.Fatalf("classification %x selectorErr%v want%x", got, selectorErr, tc.tag)
			}
			// Program a deliberately different outer family first: actual packet must miss.
			wrong := tc.tag
			wrong[21] ^= 0x30
			w := gtaWQE(sq, rtc, 0, false, tc.frame)
			copy(w[96:], wrong[:])
			userPostGTA(t, m, mem, uar, sq, w)
			if mem.data[0x4003f] != 0 {
				t.Fatal("classification definer rejected at queue")
			}
			link.rx = append(link.rx, tc.frame)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if m.objects[resourceKey{0x908, 1}].consumer != 0 {
				t.Fatal("wrong family matched")
			}
			w = gtaWQE(sq, rtc, 2, false, tc.frame)
			copy(w[96:], tc.tag[:])
			userPostGTA(t, m, mem, uar, sq, w)
			link.rx = append(link.rx, tc.frame)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if m.objects[resourceKey{0x908, 1}].consumer != 1 || !bytes.Equal(mem.data[0x60ffa:0x61000], tc.frame[:6]) || !bytes.Equal(mem.data[0x64000:0x64000+len(tc.frame)-6], tc.frame[6:]) {
				t.Fatal("classification did not deliver unchanged frame")
			}
		})
	}
}
func TestHWSClassificationMaskBoundaries(t *testing.T) {
	m, _ := sfManager(t)
	in := classificationDefiner(t, 0)
	id := mustCommand(t, m, 0xa00, in)
	def := m.hwsLeaves[resourceKey{hwsDefiner, id}]
	match := packetMatch(innerTuple(false, false, 6, 1))
	for _, at := range []int{8, 13, 16, 21} {
		copyDef := *def
		if at == 21 {
			copyDef.context[96+at] |= 0x40 // Outer low bits now select the first VLAN qualifier.
		} else {
			copyDef.context[96+at] |= 1
		}
		if _, selectorErr := m.selectTag(&copyDef, match); selectorErr == nil {
			t.Fatal("reserved classification bit accepted")
		}
	}
	partial := *def
	partial.context[96+21] = 0x10
	tag, selectorErr := m.selectTag(&partial, match)
	if selectorErr != nil || tag[21] != 0x10 {
		t.Fatal("partial classification mask")
	}
	bad := *def
	bad.context[32] = 15
	if _, selectorErr := m.selectTag(&bad, match); selectorErr == nil {
		t.Fatal("unsupported HL selector accepted")
	}
}

func TestHWSClassificationCapturedZeroRule(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, _ := classificationFixture(t)
	w, err := hex.DecodeString("0000002c0000a608000000080000000500000000600000030000000b00000004000000090000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	// Normalize only the queue, RTC and typed STC slot references to the
	// fixture; preserve the captured opcode/control and all-zero match tag.
	binary.BigEndian.PutUint32(w[4:], sq<<8|8)
	binary.BigEndian.PutUint32(w[12:], rtc)
	// The actual slot9 is C1→B COPY, which consumes DW6/DW7 under
	// combo3; it is not a NOP or a fifth standalone action selector.
	stc := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:36])
	copyAction := stcModify(uid, stc, 3, 5, 6, 0)
	copy(copyAction[48:], []byte{0x30, 0x52, 0, 0, 0, 0x50, 0, 0})
	mustCommand(t, m, 0xa01, copyAction)
	for i := 0; i < 4; i++ {
		v := uint32(i)
		if i == 0 {
			v |= 3 << 29
		}
		binary.BigEndian.PutUint32(w[20+4*i:], v)
	}
	userPostGTA(t, m, mem, uar, sq, w)
	if mem.data[0x4003f] != 0 {
		t.Fatalf("captured zero-rule CQE%x", mem.data[0x4003f])
	}
	frame := ethernetFrame()
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.objects[resourceKey{0x908, 1}].consumer != 1 {
		t.Fatal("zero-classification rule failed to receive non-IP packet")
	}
}

func TestHWSClassificationQueuedProtocolAndInnerMisses(t *testing.T) {
	cases := []struct {
		name string
		good []byte
		bad  [][]byte
		tag  [44]byte
	}{
		{"outer-protocol", innerTuple(false, false, 6, 1), [][]byte{innerTuple(false, false, 17, 1)}, classTag(0x14, 0x10, 0, 0)},
		{"inner-family-protocol", vxlanFrame(innerTuple(true, false, 6, 1), false, false), [][]byte{vxlanFrame(innerTuple(false, false, 6, 1), false, false), vxlanFrame(innerTuple(true, false, 17, 1), false, false)}, classTag(0x18, 0x20, 0x24, 0x10)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			m, mem, link, _, uar, sq, rtc, _ := classificationFixture(t)
			w := gtaWQE(sq, rtc, 0, false, tc.good)
			copy(w[96:], tc.tag[:])
			userPostGTA(t, m, mem, uar, sq, w)
			for _, frame := range tc.bad {
				link.rx = append(link.rx, frame)
				if err := m.HandleEvents(); err != nil {
					t.Fatal(err)
				}
				if m.objects[resourceKey{0x908, 1}].consumer != 0 {
					t.Fatal("wrong protocol or inner family matched")
				}
			}
			link.rx = append(link.rx, tc.good)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if m.objects[resourceKey{0x908, 1}].consumer != 1 {
				t.Fatal("matching packet not received after misses")
			}
		})
	}
}
