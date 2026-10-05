// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestJumboRTCFormat(t *testing.T) {
	m, _ := sfManager(t)
	req := rtcRequest(t, m, 0, 0xb)
	req[40] = 5
	mustCommand(t, m, 0xa00, req)
}

func TestJumboKeysRemainDistinct(t *testing.T) {
	m, _, link, sq, rtc, table := gtaFixture(t)
	r := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	r.context[24] = 5
	d := m.rtcDefiner(r.owner, binary.BigEndian.Uint32(r.context[28:32]))
	// DW8 selects source MAC's first DW into the extra twelve bytes.
	d.context[43] = 8
	d.context[84] = 0xff
	frame := ethernetFrame()
	frame[6] = 2
	makeWQE := func(remove bool, source byte) []byte {
		w := gtaWQE(sq, rtc, 0, remove, frame)
		if !remove {
			binary.BigEndian.PutUint32(w[20:], 1<<29)
			clear(w[28:40])
		}
		w[84] = source
		return w
	}
	program := func(w []byte) {
		t.Helper()
		commit, err := m.prepareGTA(m.objects[resourceKey{0x904, sq}], w)
		if err != nil {
			t.Fatal(err)
		}
		commit()
	}
	program(makeWQE(false, 2))
	program(makeWQE(false, 4))
	if len(r.entries) != 2 {
		t.Fatal("jumbo keys collided")
	}
	gtaRoot(t, m, table)
	for _, source := range []byte{2, 4, 6} {
		frame[6] = source
		before := len(link.tx)
		if _, err := m.forwardSwitch(switchPacket{frame: frame}); err != nil {
			t.Fatal(err)
		}
		if (len(link.tx) == before+1) != (source != 6) {
			t.Fatalf("incorrect match for %d", source)
		}
	}
	program(makeWQE(false, 2))
	if len(r.entries) != 2 {
		t.Fatal("replacement added entry")
	}
	program(makeWQE(true, 2))
	if len(r.entries) != 1 {
		t.Fatal("delete removed wrong number")
	}
	frame[6] = 4
	before := len(link.tx)
	if _, err := m.forwardSwitch(switchPacket{frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != before+1 {
		t.Fatal("delete removed distinct key")
	}
}

func TestJumboSelectorsAndHash(t *testing.T) {
	m, _ := sfManager(t)
	d := capturedICMPDefiner(t)
	clear(d.context[84:])
	// Extra wire DWs select C0, C1, C2 in that order.
	d.context[43], d.context[36], d.context[37] = 148, 149, 146
	for i := 84; i < 96; i++ {
		d.context[i] = 0xff
	}
	var match [512]byte
	copy(match[236:240], []byte{1, 2, 3, 4})
	copy(match[232:236], []byte{5, 6, 7, 8})
	copy(match[228:232], []byte{9, 10, 11, 12})
	tag, err := m.selectTagFormat(d, match, 5)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 12; i++ {
		if tag[32+i] != byte(i+1) {
			t.Fatalf("extra tag=%x", tag[32:])
		}
	}
	if !allZero(tag[:32]) {
		t.Fatal("extra selectors overwrote regular bytes")
	}
	// Fixed vendor reflected CRC, no initial/final complement, wire order.
	var crc uint32
	wire := append(append([]byte{}, tag[32:]...), tag[:32]...)
	for _, b := range wire {
		crc ^= uint32(b)
		for bit := 0; bit < 8; bit++ {
			if crc&1 != 0 {
				crc = crc>>1 ^ 0xedb88320
			} else {
				crc >>= 1
			}
		}
	}
	want := uint32(byte(crc))<<24 | uint32(byte(crc>>8))<<16 | uint32(byte(crc>>16))<<8 | uint32(byte(crc>>24))
	if got := hwsTagHashFormat(tag, 5); got != want {
		t.Fatalf("hash %x want %x", got, want)
	}
	if _, err = m.selectTagFormat(d, match, 4); err == nil {
		t.Fatal("regular format accepted extra mask")
	}
	clear(d.context[84:96])
	regular, err := m.selectTagFormat(d, match, 4)
	if err != nil || !allZero(regular[32:]) {
		t.Fatalf("regular tail %x error %v", regular[32:], err)
	}
}

func TestJumboQueueActionChain(t *testing.T) {
	m, mem, link, sq, match, action, _ := actionFixture(t)
	r := m.hwsLeaves[resourceKey{hwsRTC, match}]
	r.context[24] = 5
	d := m.rtcDefiner(r.owner, binary.BigEndian.Uint32(r.context[28:32]))
	d.context[43] = 8
	d.context[84] = 0xff
	frame := ethernetFrame()
	frame[6] = 2
	postGTA(t, m, mem, sq, actionWrite(sq, action, 0, 2))
	w := gtaWQE(sq, match, 2, false, frame)
	binary.BigEndian.PutUint32(w[20:], 1<<29)
	binary.BigEndian.PutUint32(w[24:], 5)
	clear(w[28:40])
	w[84] = 2
	binary.BigEndian.PutUint32(w[80:], 2<<6)
	postGTA(t, m, mem, sq, w)
	if mem.data[0x4007f]>>4 == 0xd {
		t.Fatal("jumbo queue rejected")
	}
	if _, err := m.forwardSwitch(switchPacket{frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("jumbo did not reach action STE")
	}
	// Inline actions are not representable in a jumbo match STE.
	binary.BigEndian.PutUint32(w[28:], 2)
	if _, err := m.prepareGTA(m.objects[resourceKey{0x904, sq}], w); err == nil {
		t.Fatal("jumbo accepted inline action")
	}
}
