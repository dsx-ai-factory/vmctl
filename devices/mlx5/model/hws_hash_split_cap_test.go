// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestHWSHashSplitCapabilityContract(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for _, owner := range []uint16{0, uid} {
		for _, mode := range []uint16{0, 1} {
			in := steeringRequest(owner, 16)
			binary.BigEndian.PutUint16(in[6:], 0x36|mode)
			out := ownerStatus(t, m, 0x100, in, 4112, 0)
			// PRM payloadbit0x20 is hash_split;bit0x21 is unsupportedlinear.
			if out[20]&0xc0 != 0x80 {
				t.Fatalf("hash-split/linear flags=%02x", out[20])
			}
		}
	}
	m.switchID = 0
	for _, mode := range []uint16{0, 1} {
		in := make([]byte, 16)
		binary.BigEndian.PutUint16(in[6:], 0x36|mode)
		out := firmware(t, m, 0x100, in, 4112)
		if out[0] == 0 && out[20]&0xc0 != 0 {
			t.Fatal("nonmanager gained hash-split/linear")
		}
	}
}
func TestHWSHashSplitCapturedSingleBucket(t *testing.T) {
	// Live55b matcherattrs: INDEX1/HASH0, ALWAYS_HIT1, rows0/depth0.
	// The packet SELECT still hashes its masked tag, but every tag selects slot0.
	m, mem, link, sq, old, table := offsetFixture(t)
	in := hwsRequest(0, hwsRTC, 0, 144)
	copy(in[16:], m.hwsLeaves[resourceKey{hwsRTC, old}].context[:])
	in[39] = 0
	rtc := mustCommand(t, m, 0xa00, in)
	mustCommand(t, m, 0x93c, rtcBind(0, table, 0, rtc))
	packet := switchPacket{frame: ethernetFrame()}
	if _, err := m.forwardSwitch(packet); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 0 {
		t.Fatal("unprogrammed slot always-hit")
	}
	// A CQ ownership fault must leave the slot absent and allow one retry.
	w := offsetWQE(sq, rtc, 0, 0, false)
	copy(mem.data[0x50000:], w)
	binary.BigEndian.PutUint32(mem.data[0x31004:], 2)
	mem.failWrite = 0x4003f
	var db [8]byte
	binary.BigEndian.PutUint32(db[4:], sq<<8|1)
	if err := m.Write(2<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleEvents(); err == nil {
		t.Fatal("CQfault hidden")
	}
	if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].indexed) != 0 {
		t.Fatal("CQfault installed bucket")
	}
	mem.failWrite = ^uint64(0)
	resetGTAQueue(t, m, sq)
	postGTA(t, m, mem, sq, w)
	for _, tail := range []byte{0, 1, 3, 4, 255} {
		frame := ethernetFrame()
		frame[5] = tail
		if _, err := m.forwardSwitch(switchPacket{frame: frame}); err != nil {
			t.Fatal(err)
		}
	}
	if len(link.tx) != 5 {
		t.Fatal("storedtag compared in single bucket")
	}
	postGTA(t, m, mem, sq, offsetWQE(sq, rtc, 2, 0, true))
	if _, err := m.forwardSwitch(packet); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 5 {
		t.Fatal("deleted bucket still hits")
	}
	postGTA(t, m, mem, sq, offsetWQE(sq, rtc, 4, 1, false))
	if mem.data[0x400bf]>>4 != 0xd || len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].indexed) != 0 {
		t.Fatal("one-past bucket accepted")
	}
	for _, patch := range []struct {
		at    int
		value byte
	}{{36, 1}, {37, 0}, {37, 2}, {38, 1}, {39, 17}} {
		bad := bytes.Clone(in)
		bad[patch.at] = patch.value
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
}
