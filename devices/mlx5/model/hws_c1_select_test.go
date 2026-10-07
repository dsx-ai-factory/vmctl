// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func TestHWSC1SelectQueuedConstantAndMasks(t *testing.T) {
	for _, tc := range []struct {
		name        string
		value, mask uint32
	}{
		{"captured_zero", 0, 0xffffffff}, {"constant_full", 0xffffffff, 0xffffffff},
		{"upper_bit", 0x80000000, 0xffffffff}, {"lower_bit", 1, 0xffffffff},
		{"partial", 0x89abcdef, 0xf00f00f0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, mem, _, uid, uar, sq, rtc, stc, target, root, group := ownedNICGraph(t)
			// Exact captured definer5 and RTC12 combo4 WQE; map only resource IDs,
			// queue counter and typed STC offsets into this isolated fixture.
			def, err := hex.DecodeString("0a000002000000180000000000000000000000000000000000000000000000000000003d000000000000000000000000000000950000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000ffffffff0000000000000000")
			if err != nil {
				t.Fatal(err)
			}
			binary.BigEndian.PutUint16(def[2:], uid)
			binary.BigEndian.PutUint32(def[132:], tc.mask)
			did := mustCommand(t, m, 0xa00, def)
			ri := hwsRequest(uid, hwsRTC, 0, 144)
			copy(ri[16:], m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[:])
			binary.BigEndian.PutUint32(ri[44:], did)
			binary.BigEndian.PutUint32(ri[56:], 4)
			foreign := bytes.Clone(ri)
			binary.BigEndian.PutUint16(foreign[2:], steeringUID(t, m))
			ownerStatus(t, m, 0xa00, foreign, 16, 3)
			nextRTC := mustCommand(t, m, 0xa00, ri)
			table := steeringRequest(uid, 64)
			table[25], table[26] = 2, 0x80
			next := mustCommand(t, m, 0x930, table)
			bind := rtcBind(uid, next, nextRTC, 0)
			bind[16] = 0
			mustCommand(t, m, 0x93c, bind)
			st := stcModify(uid, stc, 5, 6, 6, 0)
			st[32] = 2 // Reparse headers without discarding metadata.
			binary.BigEndian.PutUint16(st[48:], 0x1052)
			binary.BigEndian.PutUint32(st[52:], tc.value)
			mustCommand(t, m, 0xa01, st)
			mustCommand(t, m, 0xa01, stcModify(uid, stc, 6, 0x82, 3, next))
			dynamic := bytes.Clone(st)
			binary.BigEndian.PutUint32(dynamic[12:], 7)
			clear(dynamic[52:56])
			mustCommand(t, m, 0xa01, dynamic)
			down, err := hex.DecodeString("0000d42c00000d08000000080000000c00000000800000060000000300000007000000080000000900000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000")
			if err != nil {
				t.Fatal(err)
			}
			binary.BigEndian.PutUint16(down[1:], 0)
			binary.BigEndian.PutUint32(down[4:], sq<<8|8)
			binary.BigEndian.PutUint32(down[12:], nextRTC)
			for i := 0; i < 5; i++ {
				v := uint32(i)
				if i == 0 {
					v |= 4 << 29
				}
				binary.BigEndian.PutUint32(down[20+i*4:], v)
			}
			binary.BigEndian.PutUint32(down[116:], tc.value&tc.mask)
			userPostGTA(t, m, mem, uar, sq, down)
			if mem.data[0x4003f] != 0 {
				t.Fatal("captured C1 SELECT rule rejected")
			}
			edit := gtaWQE(sq, rtc, 2, false, ethernetFrame())
			binary.BigEndian.PutUint32(edit[20:], 3<<29)
			binary.BigEndian.PutUint32(edit[24:], 6)
			binary.BigEndian.PutUint32(edit[32:], 5)
			clear(edit[36:40])
			// Shared/static SET still supplies its literal in runtime DW7.
			binary.BigEndian.PutUint32(edit[92:], tc.value)
			userPostGTA(t, m, mem, uar, sq, edit)
			mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
			check := func(want bool) {
				t.Helper()
				postTagReceive(mem, m)
				before := m.cqs[1].producer
				frame := ethernetFrame()
				original := bytes.Clone(frame)
				match := packetMatch(frame)
				binary.BigEndian.PutUint32(match[236:], 0x76543210)
				rqn, tag, b, received, result, lookupErr := m.steerPacketTagged(match, frame, 0xfedcba98, 0xabcdef)
				if lookupErr != nil {
					t.Fatal(lookupErr)
				}
				if want {
					if rqn == 0 || b != 0xfedcba98 || tag != 0xabcdef || binary.BigEndian.Uint32(result[236:]) != 0x76543210 {
						t.Fatal("C1 match lost C0/B/tag")
					}
					if _, err := m.dispatchReceive(m.objects[resourceKey{0x908, rqn}], received, tag, b, result, 0); err != nil {
						t.Fatal(err)
					}
					at := 0x40000 + int(before&3)*64
					if m.cqs[1].producer != before+1 || binary.BigEndian.Uint32(mem.data[at+36:]) != 0xfedcba98 || binary.BigEndian.Uint32(mem.data[at+56:]) != 0xabcdef || !bytes.Equal(mem.data[0x64000:0x64036], frame[6:]) {
						t.Fatal("C1-selected receive metadata/bytes mismatch")
					}
				} else if rqn != 0 || m.cqs[1].producer != before {
					t.Fatal("mismatching C1 delivered")
				}
				if !bytes.Equal(frame, original) {
					t.Fatal("caller bytes changed")
				}
			}
			check(true)
			// Flip a selected bit: same packet must miss. Flip only unselected bits:
			// the partial-mask rule must still hit, proving actual masked lookup.
			binary.BigEndian.PutUint16(edit[1:], 4)
			binary.BigEndian.PutUint32(edit[32:], 7)
			bit := tc.mask & -tc.mask
			binary.BigEndian.PutUint32(edit[92:], tc.value^bit)
			binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
			userPostGTA(t, m, mem, uar, sq, edit)
			check(false)
			binary.BigEndian.PutUint16(edit[1:], 6)
			binary.BigEndian.PutUint32(edit[92:], tc.value^^tc.mask)
			userPostGTA(t, m, mem, uar, sq, edit)
			check(true)
			binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 8, true, ethernetFrame()))
			check(false)
			assertDestroyReference(t, m, 0xa03, hwsRequest(uid, hwsDefiner, did, 16))
		})
	}
}
