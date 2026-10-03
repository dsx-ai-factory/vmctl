// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestHWSMetadataSETRuntimeQueuedReceive(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		constant, dynamic, want uint32
		offset, length          byte
		badWord                 int
	}{
		{name: "captured_zero", constant: 0xffffffff, want: 0},
		{name: "CQretry", constant: 0xffffffff, dynamic: 0x81234567, want: 0x81234567},
		{name: "dynamic", dynamic: 0x81234567, want: 0x81234567},
		{name: "zero", want: 0},
		{name: "partial", constant: 0x123, dynamic: 0xabc, offset: 4, length: 12, want: 0xfedcabc8},
		{name: "template_not_mask", constant: 0x12345678, dynamic: 0x87654321, want: 0x87654321},
		{name: "static_value_in_DW7", constant: 0xffffffff, dynamic: 0xffffffff, want: 0xffffffff},
		{name: "reserved_DW6", constant: 0xffffffff, dynamic: 0xaabbccdd, want: 0xaabbccdd, badWord: 88},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, mem, link, uid, uar, sq, rtc, stc, target, root, group := ownedNICGraph(t)
			// A second queued stage copies C1 to B; CQE metadata is independent of tag.
			create := hwsRequest(uid, hwsRTC, 0, 144)
			copy(create[16:], m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[:])
			binary.BigEndian.PutUint32(create[56:], 4)
			nextRTC := mustCommand(t, m, 0xa00, create)
			table := steeringRequest(uid, 64)
			table[25], table[26] = 2, 0x80
			next := mustCommand(t, m, 0x930, table)
			bind := rtcBind(uid, next, nextRTC, 0)
			bind[16] = 0
			mustCommand(t, m, 0x93c, bind)
			st := stcModify(uid, stc, 5, 6, 6, 0)
			// Live47 preserves10520000ffffffff in STC, but live54 proves DW7
			// authoritative even whenzero. Firmware940 below still uses its literal.
			copy(st[48:], []byte{0x10, 0x52, tc.offset, tc.length, 0xff, 0xff, 0xff, 0xff})
			binary.BigEndian.PutUint32(st[52:], tc.constant)
			mustCommand(t, m, 0xa01, st)
			q := hwsRequest(uid, hwsSTC, stc, 16)
			binary.BigEndian.PutUint32(q[12:], 5)
			out := ownerStatus(t, m, 0xa02, q, 144, 0)
			if !bytes.Equal(out[48:56], st[48:56]) {
				t.Fatal("descriptor operand changed")
			}
			foreign := bytes.Clone(st)
			binary.BigEndian.PutUint16(foreign[2:], steeringUID(t, m))
			ownerStatus(t, m, 0xa01, foreign, 16, 3)
			mustCommand(t, m, 0xa01, stcModify(uid, stc, 6, 0x82, 3, next))
			copyB := stcModify(uid, stc, 3, 5, 6, 0)
			copy(copyB[48:], []byte{0x30, 0x52, 0, 0, 0, 0x50, 0, 0})
			mustCommand(t, m, 0xa01, copyB)
			// Seed C1 so partial SET proves unselected bits survive.
			mh := metadataAlloc(0, 0, 0xfedcba98)
			mh[12] = 0
			binary.BigEndian.PutUint16(mh[16:], 0x1052)
			hid := mustCommand(t, m, 0x940, mh)
			jump := nicEntryJump(0, root, group, target)
			set(jump[64:], "flow_context", "action", 0x44)
			set(jump[64:], "flow_context", "modify_header_id", uint64(hid))
			mustCommand(t, m, 0x936, jump)
			down := gtaWQE(sq, nextRTC, 0, false, ethernetFrame())
			binary.BigEndian.PutUint32(down[20:], 3<<29)
			clear(down[36:40])
			userPostGTA(t, m, mem, uar, sq, down)
			edit := gtaWQE(sq, rtc, 2, false, ethernetFrame())
			binary.BigEndian.PutUint32(edit[20:], 3<<29)
			binary.BigEndian.PutUint32(edit[24:], 6)
			binary.BigEndian.PutUint32(edit[32:], 5)
			clear(edit[36:40])
			binary.BigEndian.PutUint32(edit[92:], tc.dynamic)
			if tc.name == "CQretry" {
				copy(mem.data[0x50080:0x50100], edit)
				binary.BigEndian.PutUint32(mem.data[0x31004:], 4)
				mem.failWrite = 0x4007f
				var db [8]byte
				binary.BigEndian.PutUint32(db[4:], sq<<8|1)
				if err := m.Write(uint64(uar)<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
					t.Fatal(err)
				}
				if err := m.HandleEvents(); err == nil {
					t.Fatal("CQ failure hidden")
				}
				if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 0 || m.objects[resourceKey{0x904, sq}].consumer != 2 || m.cqs[1].producer != 1 {
					t.Fatal("CQ failure published SET")
				}
				mem.failWrite = ^uint64(0)
				resetGTAQueue(t, m, sq)
			}
			userPostGTA(t, m, mem, uar, sq, edit)
			if mem.data[0x4007f] != 0 {
				t.Fatal("SET installation failed")
			}
			ownerStatus(t, m, 0xa01, st, 16, 6)
			if tc.badWord != 0 {
				bad := bytes.Clone(edit)
				binary.BigEndian.PutUint16(bad[1:], 4)
				binary.BigEndian.PutUint32(bad[tc.badWord:], 1)
				userPostGTA(t, m, mem, uar, sq, bad)
				if mem.data[0x400bf] != 0xd0 {
					t.Fatal("reserved operand accepted")
				}
			}
			postTagReceive(mem, m)
			before := m.cqs[1].producer
			frame := ethernetFrame()
			original := bytes.Clone(frame)
			link.rx = append(link.rx, frame)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			at := 0x40000 + int(before&3)*64
			if m.cqs[1].producer != before+1 || binary.BigEndian.Uint32(mem.data[at+36:]) != tc.want {
				t.Fatalf("SET/COPYB result=%08x want=%08x", binary.BigEndian.Uint32(mem.data[at+36:]), tc.want)
			}
			if binary.BigEndian.Uint32(mem.data[at+56:]) != 0 || !bytes.Equal(frame, original) || !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) || !bytes.Equal(mem.data[0x64000:0x64036], frame[6:]) {
				t.Fatal("SET changed tag or Ethernet bytes")
			}
			if tc.badWord == 0 {
				binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
				userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, true, frame))
				mustCommand(t, m, 0xa01, st)
				postTagReceive(mem, m)
				before = m.cqs[1].producer
				link.rx = append(link.rx, frame)
				if err := m.HandleEvents(); err != nil {
					t.Fatal(err)
				}
				if m.cqs[1].producer != before {
					t.Fatal("deleted SET entry delivered")
				}
			}
		})
	}
}
