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

func rssTable(t *testing.T, m *Model, uid uint16, ids ...uint32) (uint32, []byte) {
	t.Helper()
	in := steeringRequest(uid, 272+4*len(ids))
	set(in[32:], "rqtc", "rqt_max_size", uint64(len(ids)))
	set(in[32:], "rqtc", "rqt_actual_size", uint64(len(ids)))
	for i, id := range ids {
		binary.BigEndian.PutUint32(in[272+4*i:], id)
	}
	return mustCommand(t, m, 0x916, in), in
}
func rssInput(uid uint16, id uint32) []byte {
	in := steeringRequest(uid, 272)
	set(in[32:], "tirc", "disp_type", 1)
	set(in[32:], "tirc", "indirect_table", uint64(id))
	set(in[32:], "tirc", "rx_hash_fn", 2)
	key := []byte{0x6d, 0x5a, 0x56, 0xda, 0x25, 0x5b, 0x0e, 0xc2, 0x41, 0x67, 0x25, 0x3d, 0x43, 0xa3, 0x8f, 0xb0, 0xd0, 0xca, 0x2b, 0xcb, 0xae, 0x7b, 0x30, 0xb4, 0x77, 0xcb, 0x2d, 0xa3, 0x80, 0x30, 0xf2, 0x0c, 0x6a, 0x42, 0xb7, 0x3b, 0xbe, 0xac, 0x01, 0xfa}
	copy(section(in[32:], "tirc", "rx_hash_toeplitz_key"), key)
	return in
}
func TestOwnedRSSCaptureAndSelectors(t *testing.T) {
	m, _, _, uid, _, _, _, rq, _ := ownedReceiveFixture(t)
	rqt, _ := rssTable(t, m, uid, rq)
	in, err := hex.DecodeString("0900000200000000000000000000000000000000000000000000000000000000000000001000000000000000000000000000000000000000000000000000000000000015200000002cc681d15bdbf4f7fca28319db1a3e946b9e38d92c9c03d1ad9944a7d9563d59063c25f3fc1fdc2a00000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint16(in[2:], uid)
	set(in[32:], "tirc", "indirect_table", uint64(rqt))
	tir := mustCommand(t, m, 0x900, in)
	if got := rssHash(m.objects[resourceKey{0x900, tir}].context, [512]byte{}); got != 0 {
		t.Fatalf("empty selector hash %x", got)
	}
	for _, name := range []string{"rx_hash_field_selector_inner", "rx_hash_field_selector_outer"} {
		bad := bytes.Clone(in)
		s := section(bad[32:], "tirc", name)
		set(s, "rx_hash_field_select", "selected_fields", 32)
		ownerStatus(t, m, 0x900, bad, 16, 3)
	}
	for _, name := range []string{"rx_hash_symmetric"} {
		bad := bytes.Clone(in)
		set(bad[32:], "tirc", name, 1)
		ownerStatus(t, m, 0x900, bad, 16, 3)
	}
	m.objects[resourceKey{0x916, rqt}].owner++
	ownerStatus(t, m, 0x900, in, 16, 3)
	m.objects[resourceKey{0x916, rqt}].owner--
	// Independent 82599 verification vectors published in DPDK app/test/test_thash.c.
	for _, v6 := range []bool{false, true} {
		for _, udp := range []bool{false, true} {
			req := rssInput(uid, rqt)
			sel := section(req[32:], "tirc", "rx_hash_field_selector_outer")
			if v6 {
				set(sel, "rx_hash_field_select", "l3_prot_type", 1)
			}
			if udp {
				set(sel, "rx_hash_field_select", "l4_prot_type", 1)
			}
			var match [512]byte
			want3, want4 := uint32(0x323e8fc2), uint32(0x51ccc178)
			if v6 {
				copy(match[32:48], []byte{0x3f, 0xfe, 0x25, 1, 2, 0, 0x1f, 0xff, 0, 0, 0, 0, 0, 0, 0, 7})
				copy(match[48:64], []byte{0x3f, 0xfe, 0x25, 1, 2, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0, 1})
				want3, want4 = 0x2cc18cd5, 0x40207d3d
			} else {
				copy(match[44:48], []byte{66, 9, 149, 187})
				copy(match[60:64], []byte{161, 142, 100, 80})
			}
			off := 20
			if udp {
				off = 28
			}
			binary.BigEndian.PutUint16(match[off:], 2794)
			binary.BigEndian.PutUint16(match[off+2:], 1766)
			for _, fields := range []uint64{3, 15} {
				set(sel, "rx_hash_field_select", "selected_fields", fields)
				id := mustCommand(t, m, 0x900, req)
				want := want3
				if fields == 15 {
					want = want4
				}
				if got := rssHash(m.objects[resourceKey{0x900, id}].context, match); got != want {
					t.Fatalf("v6=%v udp=%v fields=%d hash=%x want=%x", v6, udp, fields, got, want)
				}
			}
		}
	}
}
func TestOwnedRSSQueuedHairpinAndMutation(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, stc, target, root, group := ownedNICGraph(t)
	_, rq0 := makeHairpinPair(t, m, uid, 16, 10)
	_, rq1 := makeHairpinPair(t, m, uid, 16, 10)
	rid, update := rssTable(t, m, uid, rq0, rq1)
	in := rssInput(uid, rid)
	set(section(in[32:], "tirc", "rx_hash_field_selector_outer"), "rx_hash_field_select", "selected_fields", 15)
	tid := mustCommand(t, m, 0x900, in)
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x81, 3, tid))
	frame := ethernetFrame()
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, frame))
	if mem.data[0x4003f] != 0 {
		t.Fatal("indirect GTA failed")
	}
	mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
	binary.BigEndian.PutUint32(update[8:], rid)
	binary.BigEndian.PutUint64(update[16:], 1)
	before := bytes.Clone(m.objects[resourceKey{0x916, rid}].context)
	binary.BigEndian.PutUint32(update[272:], rq1)
	ownerStatus(t, m, 0x917, update, 16, 6)
	if !bytes.Equal(before, m.objects[resourceKey{0x916, rid}].context) {
		t.Fatal("busy update changed members")
	}
	binary.BigEndian.PutUint32(update[272:], rq0)
	ownerStatus(t, m, 0x918, resourceIn(uid, rid), 16, 6)
	assertIncomingReference(t, m, resourceKey{0x908, rq0})
	link.rx = append(link.rx, frame)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("indirect hairpin did not forward unchanged packet")
	}
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, true, frame))
	mustCommand(t, m, 0x917, update)
	m.objects[resourceKey{0x908, rq1}].owner++
	ownerStatus(t, m, 0x917, update, 16, 3)
	ownerStatus(t, m, 0xa01, stcModify(uid, stc, 1, 0x81, 3, tid), 16, 3)
	m.objects[resourceKey{0x908, rq1}].owner--
	// Every member is checked, including the unselected one.
	pd := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[16:20]) & 0xffffff
	normal := m.objects[resourceKey{0x908, 1}]
	if normal == nil || normal.hairpin {
		t.Fatal("normal fixture RQ absent")
	}
	set(normal.context[48:], "wq", "pd", uint64(pd+1))
	binary.BigEndian.PutUint32(update[276:], 1)
	mustCommand(t, m, 0x917, update)
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, false, frame))
	if mem.data[0x400bf] != 0xd0 {
		t.Fatalf("foreign PD installation CQE %x", mem.data[0x400bf])
	}
	if m.hwsRQTActive(rid) {
		t.Fatal("rejected publication retained RQT usage")
	}
}

func TestOwnedRSSQueuedTupleSelection(t *testing.T) {
	for _, v6 := range []bool{false, true} {
		for _, udp := range []bool{false, true} {
			t.Run(fmt.Sprintf("v6=%v/udp=%v", v6, udp), func(t *testing.T) {
				m, mem, link, uid, uar, sq, rtc, stc, target, root, group := ownedNICGraph(t)
				_, hairpin := makeHairpinPair(t, m, uid, 16, 10)
				rid, _ := rssTable(t, m, uid, 1, hairpin)
				in := rssInput(uid, rid)
				sel := section(in[32:], "tirc", "rx_hash_field_selector_outer")
				set(sel, "rx_hash_field_select", "selected_fields", 15)
				if v6 {
					set(sel, "rx_hash_field_select", "l3_prot_type", 1)
				}
				if udp {
					set(sel, "rx_hash_field_select", "l4_prot_type", 1)
				}
				tid := mustCommand(t, m, 0x900, in)
				mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x81, 3, tid))
				frame := make([]byte, 80)
				copy(frame, ethernetFrame()[:12])
				proto := byte(6)
				if udp {
					proto = 17
				}
				l4 := 34
				want := uint32(0xafc7327f)
				if v6 {
					binary.BigEndian.PutUint16(frame[12:], 0x86dd)
					frame[14] = 0x60
					frame[20] = proto
					binary.BigEndian.PutUint16(frame[18:], 26)
					copy(frame[22:38], []byte{0x3f, 0xfe, 0x25, 1, 2, 0, 0x1f, 0xff, 0, 0, 0, 0, 0, 0, 0, 7})
					copy(frame[38:54], []byte{0x3f, 0xfe, 0x25, 1, 2, 0, 0, 3, 0, 0, 0, 0, 0, 0, 0, 1})
					l4 = 54
					want = 0x40207d3d
					binary.BigEndian.PutUint16(frame[l4:], 2794)
					binary.BigEndian.PutUint16(frame[l4+2:], 1766)
				} else {
					binary.BigEndian.PutUint16(frame[12:], 0x800)
					frame[14] = 0x45
					frame[23] = proto
					binary.BigEndian.PutUint16(frame[16:], 66)
					copy(frame[26:30], []byte{38, 27, 205, 30})
					copy(frame[30:34], []byte{209, 142, 163, 6})
					binary.BigEndian.PutUint16(frame[l4:], 48228)
					binary.BigEndian.PutUint16(frame[l4+2:], 2217)
				}
				if udp {
					binary.BigEndian.PutUint16(frame[l4+4:], uint16(len(frame)-l4))
				} else {
					frame[l4+12] = 5 << 4
				}
				if got := rssHash(in[32:], packetMatch(frame)); got != want {
					t.Fatalf("packet oracle %x want%x", got, want)
				}
				userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, frame))
				mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
				link.rx = append(link.rx, frame)
				if err := m.HandleEvents(); err != nil {
					t.Fatal(err)
				}
				if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) || m.objects[resourceKey{0x908, 1}].consumer != 0 {
					t.Fatal("odd hash did not exclusively select hairpin")
				}
				// Retire the rule, replace the TIR key with zero through a new TIR, then
				// queue the rule again. Zero hash selects the real registered ordinary RQ.
				userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, true, frame))
				clear(section(in[32:], "tirc", "rx_hash_toeplitz_key"))
				tid = mustCommand(t, m, 0x900, in)
				mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x81, 3, tid))
				userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, false, frame))
				link.rx = append(link.rx, frame)
				if err := m.HandleEvents(); err != nil {
					t.Fatal(err)
				}
				if len(link.tx) != 1 || m.objects[resourceKey{0x908, 1}].consumer != 1 || mem.data[0x400ff] != 0x20 || !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) || !bytes.Equal(mem.data[0x64000:0x64000+len(frame)-6], frame[6:]) {
					t.Fatal("zero key did not select ordinary translated receive")
				}
			})
		}
	}
}
