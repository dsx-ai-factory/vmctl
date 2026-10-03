// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestMetadataReviewOverlapAndFullWidth(t *testing.T) {
	for _, tc := range []struct {
		name        string
		src, dst, n byte
		want        uint32
	}{
		{"overlap_right", 8, 4, 16, 0x12334568},
		{"overlap_left", 4, 8, 16, 0x12456778},
		{"full_width", 0, 0, 0, 0x12345678},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := make([]byte, 8)
			binary.BigEndian.PutUint16(a, 0x3053)
			a[2], a[3] = tc.src, tc.n
			binary.BigEndian.PutUint16(a[4:], 0x53)
			a[6] = tc.dst
			action, ok := parseMetadataAction(a)
			if !ok {
				t.Fatal("valid overlapping COPY rejected")
			}
			var match [512]byte
			binary.BigEndian.PutUint32(match[228:], 0x12345678)
			action.apply(&match)
			if got := binary.BigEndian.Uint32(match[228:]); got != tc.want {
				t.Fatalf("COPY got %08x want %08x", got, tc.want)
			}
		})
	}
	a := make([]byte, 8)
	binary.BigEndian.PutUint16(a, 0x1056)
	binary.BigEndian.PutUint32(a[4:], 0xfedcba98)
	action, ok := parseMetadataAction(a)
	if !ok {
		t.Fatal("full-width SET rejected")
	}
	var match [512]byte
	action.apply(&match)
	if got := binary.BigEndian.Uint32(match[216:]); got != 0xfedcba98 {
		t.Fatalf("SET got %08x", got)
	}
}

func TestHWSMetadataReviewQueuedNICReceive(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, stc, target, root, group := ownedNICGraph(t)
	def := hwsRequest(uid, hwsDefiner, 0, 144)
	def[35] = 61
	// Match C4 and unchanged C0 after editing. HL selectors are primary OFED DW indices.
	def[51], def[50] = 144, 148
	binary.BigEndian.PutUint32(def[132:], 0xffffffff)
	binary.BigEndian.PutUint32(def[128:], 0xffffffff)
	did := mustCommand(t, m, 0xa00, def)
	create := hwsRequest(uid, hwsRTC, 0, 144)
	copy(create[16:], m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[:])
	binary.BigEndian.PutUint32(create[44:], did)
	binary.BigEndian.PutUint32(create[56:], 4)
	nextRTC := mustCommand(t, m, 0xa00, create)
	table := steeringRequest(uid, 64)
	table[25], table[26] = 2, 0x80
	next := mustCommand(t, m, 0x930, table)
	bind := rtcBind(uid, next, nextRTC, 0)
	bind[16] = 0
	mustCommand(t, m, 0x93c, bind)
	st := stcModify(uid, stc, 5, 6, 6, 0)
	binary.BigEndian.PutUint16(st[48:], 0x1055)
	mustCommand(t, m, 0xa01, st)
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 6, 0x82, 3, next))
	frame := ethernetFrame()
	original := bytes.Clone(frame)
	down := gtaWQE(sq, nextRTC, 0, false, frame)
	clear(down[96:])
	binary.BigEndian.PutUint32(down[116:], 0x12345678)
	userPostGTA(t, m, mem, uar, sq, down)
	edit := gtaWQE(sq, rtc, 2, false, frame)
	binary.BigEndian.PutUint32(edit[20:], 3<<29)
	binary.BigEndian.PutUint32(edit[24:], 6)
	binary.BigEndian.PutUint32(edit[32:], 5)
	clear(edit[36:40])
	binary.BigEndian.PutUint32(edit[92:], 0x12345678)
	userPostGTA(t, m, mem, uar, sq, edit)
	mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
	before := m.cqs[1].producer
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[1].producer != before+1 || !bytes.Equal(mem.data[0x60ffa:0x61000], original[:6]) || !bytes.Equal(mem.data[0x64000:0x64036], original[6:]) {
		t.Fatal("metadata match did not deliver unchanged frame to owned RQ")
	}
	// Post another RQ descriptor, then replace the edit with a nonmatching value.
	// No completion proves metadata matching, rather than a catch-all receive path.
	copy(mem.data[0x52010:0x52020], mem.data[0x52000:0x52010])
	binary.BigEndian.PutUint32(mem.data[0x32000:], 2)
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, true, frame))
	binary.BigEndian.PutUint16(edit[1:3], 6)
	binary.BigEndian.PutUint32(edit[92:], 0x87654321)
	userPostGTA(t, m, mem, uar, sq, edit)
	before = m.cqs[1].producer
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[1].producer != before {
		t.Fatal("nonmatching metadata bypassed downstream rule")
	}
	if len(link.tx) != 0 || !bytes.Equal(frame, original) {
		t.Fatal("metadata edit changed frame or transmitted it")
	}
}
