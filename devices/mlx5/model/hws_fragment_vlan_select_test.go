// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"os"
	"testing"
	"time"
)

func fragmentDef74(t *testing.T, uid uint16) []byte {
	t.Helper()
	b, e := os.ReadFile("testdata/fragment-vlan-definer27-74.bin")
	if e != nil {
		t.Fatal(e)
	}
	binary.BigEndian.PutUint16(b[2:], uid)
	return b
}
func TestHWSFragmentVLANCapturedQueue(t *testing.T) {
	m, mem, _, uid, uar, sq, old, target, _, _ := userEntryFixture(t)
	did := mustCommand(t, m, 0xa00, fragmentDef74(t, uid))
	ri := hwsRequest(uid, hwsRTC, 0, 144)
	copy(ri[16:], m.hwsLeaves[resourceKey{hwsRTC, old}].context[:])
	binary.BigEndian.PutUint32(ri[44:], did)
	rtc := mustCommand(t, m, 0xa00, ri)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
	stc := binary.BigEndian.Uint32(ri[48:])
	pd := binary.BigEndian.Uint32(ri[32:]) & 0xffffff
	base := mustCommand(t, m, 0x939, counterPDRequest(uid, pd, 8))
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 0, 0x14, 0, base))
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x83, 3, 0))
	w, e := os.ReadFile("testdata/fragment-vlan-wqe-74.bin")
	if e != nil {
		t.Fatal(e)
	}
	binary.BigEndian.PutUint32(w[4:], sq<<8|8)
	binary.BigEndian.PutUint32(w[12:], rtc)
	for i := 0; i < 5; i++ {
		v := uint32(i)
		if i == 0 {
			v |= 4 << 29
		}
		binary.BigEndian.PutUint32(w[20+4*i:], v)
	}
	userPostGTA(t, m, mem, uar, sq, w)
	if mem.data[0x4003f]>>4 == 0xd || len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 1 {
		t.Fatal("captured fragment/VLAN rule rejected")
	}
	match := packetMatch(tupleFrame58(false, false))
	binary.BigEndian.PutUint32(match[236:], 0x00010000)
	tag, selectorErr := m.selectTag(m.hwsLeaves[resourceKey{hwsDefiner, did}], match)
	if selectorErr != nil || !bytes.Equal(tag[:32], w[96:]) {
		t.Fatalf("literal captured tag mismatch %x", tag)
	}
	hit, _, selectorErr := m.rtcMatch(m.tables[target], match)
	if selectorErr != nil || hit == nil || hit.action&2 == 0 || hit.counter != base+128 {
		t.Fatal("captured rule did not match DROP/counter")
	}
	packet := &flowPacket{frame: tupleFrame58(false, false), registerA: 7, registerB: 8, flowTag: 9}
	_, after, evaluation, lookupErr := m.evaluateFlowPacket(target, match, packet, time.Time{})
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	evaluation.commit()
	if m.flowCounters[base+128].packets != 1 || after != match || packet.registerA != 7 || packet.registerB != 8 || packet.flowTag != 9 {
		t.Fatal("queued DROP accounting or metadata changed")
	}
	set(match[:], "fte_match_set_lyr_2_4", "frag", 1)
	hit, _, selectorErr = m.rtcMatch(m.tables[target], match)
	if selectorErr != nil {
		t.Fatal(selectorErr)
	}
	if hit != nil {
		t.Fatal("fragment matched unfragmented rule")
	}
	set(match[:], "fte_match_set_lyr_2_4", "frag", 0)
	set(match[:], "fte_match_set_lyr_2_4", "cvlan_tag", 1)
	hit, _, selectorErr = m.rtcMatch(m.tables[target], match)
	if selectorErr != nil {
		t.Fatal(selectorErr)
	}
	if hit != nil {
		t.Fatal("VLAN matched untagged rule")
	}
}
func TestHWSFragmentVLANPacketTags(t *testing.T) {
	m, _ := sfManager(t)
	d := &hwsLeaf{}
	copy(d.context[:], fragmentDef74(t, 0)[16:])
	for _, tc := range []struct {
		name           string
		ether, frag    uint16
		vlan, fragment byte
	}{{"plain", 0, 0, 0, 0}, {"DF", 0, 0x4000, 0, 0}, {"MF", 0, 0x2000, 0, 0x10}, {"offset", 0, 1, 0, 0x10}, {"cvlan", 0x8100, 0, 2, 0}, {"svlan_fragment", 0x88a8, 0x2001, 1, 0x10}} {
		t.Run(tc.name, func(t *testing.T) {
			f := tupleFrame58(false, false)
			binary.BigEndian.PutUint16(f[20:], tc.frag)
			if tc.ether != 0 {
				f = append(append(append([]byte{}, f[:12]...), 0, 0, 0, 7), f[12:]...)
				binary.BigEndian.PutUint16(f[12:], tc.ether)
			}
			match := packetMatch(f)
			binary.BigEndian.PutUint32(match[224:], 0xaabbccdd)
			binary.BigEndian.PutUint32(match[236:], 0x12345678)
			var expected [44]byte
			expected[8] = 0x12
			expected[9] = 0x34
			copy(expected[13:16], []byte{0xbb, 0xcc, 0xdd})
			expected[16] = tc.fragment
			expected[17] = 0x10 | tc.vlan
			expected[22] = 8
			before := match
			tag, selectorErr := m.selectTag(d, match)
			if selectorErr != nil || tag != expected || match != before {
				t.Fatalf("tag %x want%x valid%v", tag, expected, selectorErr)
			}
			p := flowPacket{frame: tupleFrame58(false, false), registerA: 3, registerB: 4, flowTag: 5}
			p.refresh(&match)
			tag, selectorErr = m.selectTag(d, match)
			if selectorErr != nil || tag[16] != 0 || tag[17] != 0x10 || match[224] != 0xaa || p.registerA != 3 || p.registerB != 4 || p.flowTag != 5 {
				t.Fatal("reparse did not clear fields/preserve metadata")
			}
		})
	}
}
func TestHWSFragmentVLANUnknownMasks(t *testing.T) {
	m, _ := sfManager(t)
	for _, tc := range []struct{ src, mask byte }{{8, 1}, {8, 0x20}, {9, 0x40}, {24, 0x10}, {25, 3}, {10, 0xff}} {
		d := &hwsLeaf{}
		d.context[51] = tc.src
		d.context[127] = tc.mask
		if _, selectorErr := m.selectTag(d, packetMatch(tupleFrame58(false, false))); selectorErr == nil {
			t.Fatalf("unsupported HL%d mask%x accepted", tc.src, tc.mask)
		}
	}
}
