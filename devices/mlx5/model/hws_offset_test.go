// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func offsetFixture(t *testing.T) (*Model, *memory, *testLink, uint32, uint32, uint32) {
	t.Helper()
	m, mem, link, sqn, old, table := gtaFixture(t)
	in := hwsRequest(0, hwsRTC, 0, 144)
	copy(in[16:], m.hwsLeaves[resourceKey{hwsRTC, old}].context[:])
	in[32], in[37] = 0x40, 1 // update BY_OFFSET; hash access, one hash definer.
	rtc := mustCommand(t, m, 0xa00, in)
	mustCommand(t, m, 0x93c, rtcBind(0, table, 0, rtc))
	gtaRoot(t, m, table)
	return m, mem, link, sqn, rtc, table
}
func offsetWQE(sqn, rtc uint32, counter uint16, index uint32, remove bool) []byte {
	w := gtaWQE(sqn, rtc, counter, remove, ethernetFrame())
	op := index
	if remove {
		op |= 1 << 28
	}
	binary.BigEndian.PutUint32(w[16:], op)
	// In hash-split RTCs the STE's stored comparison tag is irrelevant.
	for i := 96; i < len(w); i++ {
		w[i] = 0xa5
	}
	return w
}
func TestHWSOffsetHashSplitQueuePacketEffects(t *testing.T) {
	m, mem, link, sqn, rtc, table := offsetFixture(t)
	// Vendor CRC vectors for our SELECT DMAC tag: tail1 -> index1, tail3 ->
	// index1, tail4 -> index2. Different tags deliberately collide at index1.
	postGTA(t, m, mem, sqn, offsetWQE(sqn, rtc, 0, 1, false))
	if mem.data[0x4003f] != 0 {
		t.Fatal("offset activation failed")
	}
	for _, tail := range []byte{1, 3, 4} {
		frame := ethernetFrame()
		frame[5] = tail
		if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
			t.Fatal(err)
		}
	}
	if len(link.tx) != 2 || link.tx[0][5] != 1 || link.tx[1][5] != 3 {
		t.Fatal("hash split compared stored tags or ignored hash index")
	}
	if !bytes.Equal(link.tx[0], ethernetFrame()) {
		t.Fatal("offset forwarding edited frame")
	}
	stc := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:36])
	mustCommand(t, m, 0xa01, stcModify(0, stc, 5, 0x83, 3, 0))
	drop := offsetWQE(sqn, rtc, 2, 1, false)
	binary.BigEndian.PutUint32(drop[24:], 5)
	postGTA(t, m, mem, sqn, drop)
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 2 {
		t.Fatal("indexed replacement did not DROP")
	}
	assertDestroyReference(t, m, 0xa03, hwsRequest(0, hwsRTC, rtc, 16))
	mustCommand(t, m, 0x93c, rtcBind(0, table, 0, 0))
	postGTA(t, m, mem, sqn, offsetWQE(sqn, rtc, 4, 1, true))
	mustCommand(t, m, 0x93c, rtcBind(0, table, 0, rtc))
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: ethernetFrame()}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 2 || binary.BigEndian.Uint16(mem.data[0x400bc:]) != 4 {
		t.Fatal("indexed deletion or completion ordering failed")
	}
	mustCommand(t, m, 0x93c, rtcBind(0, table, 0, 0))
	mustCommand(t, m, 0xa01, stcModify(0, stc, 5, 0x86, 3, 0))
	mustCommand(t, m, 0xa03, hwsRequest(0, hwsRTC, rtc, 16))
}

func TestHWSOffsetValidationAndCQAtomicity(t *testing.T) {
	m, mem, _, sqn, rtc, table := offsetFixture(t)
	leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	for _, index := range []uint32{4, 0xfffffff} {
		postGTA(t, m, mem, sqn, offsetWQE(sqn, rtc, 0, index, false))
		if len(leaf.indexed) != 0 || get(m.objects[resourceKey{0x904, sqn}].context, "sqc", "state") != 3 {
			t.Fatal("out-of-range index changed storage")
		}
		resetGTAQueue(t, m, sqn)
	}
	// CQ ownership DMA fails before publication: the indexed slot stays empty.
	copy(mem.data[0x50000:], offsetWQE(sqn, rtc, 0, 1, false))
	binary.BigEndian.PutUint32(mem.data[0x31004:], 2)
	mem.failWrite = 0x400bf
	var db [8]byte
	binary.BigEndian.PutUint32(db[4:], sqn<<8|1)
	if err := m.Write(2<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleEvents(); err == nil {
		t.Fatal("CQ DMA failure hidden")
	}
	if len(leaf.indexed) != 0 || m.objects[resourceKey{0x904, sqn}].consumer != 0 {
		t.Fatal("unpublished indexed update committed")
	}
	assertSTCUsageMatchesScan(t, m)
	mem.failWrite = ^uint64(0)
	resetGTAQueue(t, m, sqn)
	ringOwnedSQ(t, m, 2, sqn)
	if len(leaf.indexed) != 1 || mem.data[0x400bf] != 0 {
		t.Fatal("indexed activation could not retry")
	}
	assertSTCUsageMatchesScan(t, m)
	// PD references must exclude the update-mode bits in the same word.
	pd := make([]byte, 16)
	binary.BigEndian.PutUint32(pd[8:], binary.BigEndian.Uint32(leaf.context[16:20])&0xffffff)
	ownerStatus(t, m, 0x801, pd, 16, 6)
	assertDestroyReference(t, m, 0xa03, hwsRequest(0, hwsRTC, rtc, 16))
	mustCommand(t, m, 0x93c, rtcBind(0, table, 0, 0))
}
func TestHWSOffsetOverlappingRTCsCannotOverwriteEachOther(t *testing.T) {
	m, mem, _, sqn, rtc, _ := offsetFixture(t)
	in := hwsRequest(0, hwsRTC, 0, 144)
	copy(in[16:], m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[:])
	other := mustCommand(t, m, 0xa00, in)
	postGTA(t, m, mem, sqn, offsetWQE(sqn, rtc, 0, 1, false))
	postGTA(t, m, mem, sqn, offsetWQE(sqn, other, 2, 1, false))
	if mem.data[0x4007f] != 0xd0 || len(m.hwsLeaves[resourceKey{hwsRTC, other}].indexed) != 0 {
		t.Fatal("overlapping RTC stole indexed slot")
	}
	resetGTAQueue(t, m, sqn)
	postGTA(t, m, mem, sqn, offsetWQE(sqn, rtc, 0, 1, true))
	postGTA(t, m, mem, sqn, offsetWQE(sqn, other, 2, 1, false))
	if len(m.hwsLeaves[resourceKey{hwsRTC, other}].indexed) != 1 {
		t.Fatal("deletion did not release physical slot")
	}
	// Unsupported modes must remain visible errors, including reserved reparse modes.
	for _, patch := range []struct {
		at    int
		value byte
	}{{32, 0x51}, {32, 0x60}, {32, 0x80}, {37, 0}, {37, 0x11}, {38, 1}, {39, 8}} {
		bad := bytes.Clone(in)
		bad[patch.at] = patch.value
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	m.resetResources()
	if len(m.hwsLeaves) != 0 {
		t.Fatal("reset retained indexed graph")
	}
}
func TestHWSOffsetCRCSourceVectorsAndPartialMask(t *testing.T) {
	// Constants generated by the unmodified DPDK mlx5dr_crc32_calc routine.
	want := []uint32{0x9f9e3bec, 0x7745c055, 0x0e2fbd44, 0xe6f446fd, 0xfcfb4766, 0x1420bcdf, 0x6d4ac1ce, 0x85913a77}
	for n, expected := range want {
		var tag [44]byte
		tag[20], tag[17] = 2, byte(n)
		if got := hwsTagHash(tag); got != expected {
			t.Fatalf("CRC%d=%08x want%08x", n, got, expected)
		}
	}
	m, mem, link, sqn, rtc, table := offsetFixture(t)
	old := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	defID := binary.BigEndian.Uint32(old.context[28:32])
	def := hwsRequest(0, hwsDefiner, 0, 144)
	copy(def[16:], m.hwsLeaves[resourceKey{hwsDefiner, defID}].context[:])
	def[16+113] = 0xfe // Ignore the least significant DMAC bit before hashing.
	did := mustCommand(t, m, 0xa00, def)
	in := hwsRequest(0, hwsRTC, 0, 144)
	copy(in[16:], old.context[:])
	binary.BigEndian.PutUint32(in[44:], did)
	masked := mustCommand(t, m, 0xa00, in)
	mustCommand(t, m, 0x93c, rtcBind(0, table, 0, masked))
	postGTA(t, m, mem, sqn, offsetWQE(sqn, masked, 0, 0, false))
	for _, tail := range []byte{0, 1} {
		frame := ethernetFrame()
		frame[5] = tail
		if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
			t.Fatal(err)
		}
	}
	if len(link.tx) != 2 {
		t.Fatal("mask was not applied before indexed hash")
	}
}
func TestHWSOffsetUsesRelativeSTESliceAndUserOwnership(t *testing.T) {
	m, mem, _, uid, uar, sqn, old, target, root, group := userEntryFixture(t)
	in := hwsRequest(uid, hwsRTC, 0, 144)
	copy(in[16:], m.hwsLeaves[resourceKey{hwsRTC, old}].context[:])
	in[32], in[37], in[39] = 0x40, 1, 1 // two slots, starting at STE offset2.
	binary.BigEndian.PutUint32(in[56:], 2)
	rtc := mustCommand(t, m, 0xa00, in)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	userPostGTA(t, m, mem, uar, sqn, offsetWQE(sqn, rtc, 0, 0, false))
	leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	if leaf.indexed[0] == nil || leaf.indexed[0].slot != 2 {
		t.Fatal("direct index was not relative to RTC STE slice")
	}
	// Same-owner hash mode must still reject nonzero GTA direct index.
	userPostGTA(t, m, mem, uar, sqn, offsetWQE(sqn, old, 2, 1, false))
	if mem.data[0x4007f] != 0xd0 || len(leaf.indexed) != 1 {
		t.Fatal("hash mode accepted direct offset")
	}
	resetGTAQueue(t, m, sqn)
	foreign := rtcRequest(t, m, steeringUID(t, m), 0xb)
	foreign[32], foreign[37] = 0x40, 1
	other := mustCommand(t, m, 0xa00, foreign)
	userPostGTA(t, m, mem, uar, sqn, offsetWQE(sqn, other, 0, 0, false))
	if mem.data[0x400bf] != 0xd0 || len(m.hwsLeaves[resourceKey{hwsRTC, other}].indexed) != 0 {
		t.Fatal("cross-UID indexed write accepted")
	}
}
