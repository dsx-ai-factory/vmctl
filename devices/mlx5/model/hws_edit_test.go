// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func etherTypeSTC(uid uint16, stc, offset uint32, reparse byte) []byte {
	in := stcModify(uid, stc, offset, 6, 6, 0)
	in[16+16] = reparse
	binary.BigEndian.PutUint16(in[48:], 0x1003)
	in[51] = 16
	return in
}
func TestHWSQueuedEtherTypeEditReparseAndNextTable(t *testing.T) {
	for _, mode := range []struct {
		name string
		stc  byte
		rtc  byte
	}{{"ignore", 0, 0}, {"dynamic", 2, 0}, {"static", 0, 0x10}, {"static_and_explicit", 2, 0x10}} {
		t.Run(mode.name, func(t *testing.T) {
			reparse := mode.stc
			m, mem, link, uid, uar, sqn, rtc, target, root, group := userEntryFixture(t)
			if mode.rtc != 0 {
				original := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
				in := hwsRequest(uid, hwsRTC, 0, 144)
				copy(in[16:], original.context[:])
				in[32] |= mode.rtc
				rtc = mustCommand(t, m, 0xa00, in)
				mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
			}
			// A non-IP packet becomes a VLAN frame after its outer EtherType changes.
			// No IP or transport checksum is present or fabricated.
			frame := ethernetFrame()
			binary.BigEndian.PutUint16(frame[12:], 0x88b5)
			binary.BigEndian.PutUint16(frame[14:], 0x0123)
			binary.BigEndian.PutUint16(frame[16:], 0x88f7)
			header := metadataAlloc(0, 0, 0x12345678)
			header[12] = 3
			hid := mustCommand(t, m, 0x940, header)
			acl, ag := ingressTable(t, m, 0, 0)
			mustCommand(t, m, 0x936, ingressRule(0, acl, ag, 0x41, hid))
			ingressRoot(t, m, 0, acl)
			leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
			sid := binary.BigEndian.Uint32(leaf.context[32:36])
			next := graphTable(t, m, uid, 2, true)
			def := hwsRequest(uid, hwsDefiner, 0, 144)
			def[35] = 61
			def[16+35], def[16+34], def[16+33] = 1, 148, 28
			binary.BigEndian.PutUint32(def[16+116:], 0xffff)
			binary.BigEndian.PutUint32(def[16+112:], 0xffffffff)
			binary.BigEndian.PutUint32(def[16+108:], 0xffff)
			did := mustCommand(t, m, 0xa00, def)
			in := hwsRequest(uid, hwsRTC, 0, 144)
			copy(in[16:], leaf.context[:])
			binary.BigEndian.PutUint32(in[44:], did)
			nextRTC := mustCommand(t, m, 0xa00, in)
			mustCommand(t, m, 0x93c, rtcBind(uid, next, 0, nextRTC))
			mustCommand(t, m, 0xa01, etherTypeSTC(uid, sid, 5, reparse))
			mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x82, 3, next))
			// Install downstream SELECT first: refreshed EtherType, preserved C0/GVMI.
			downstream := gtaWQE(sqn, nextRTC, 0, false, frame)
			clear(downstream[96:])
			binary.BigEndian.PutUint32(downstream[112:], 0x12345678)
			binary.BigEndian.PutUint16(downstream[110:], uint16(get(m.caps[:], "cmd_hca_cap", "vhca_id")))
			binary.BigEndian.PutUint16(downstream[118:], 0x88f7)
			userPostGTA(t, m, mem, uar, sqn, downstream)
			edit := gtaWQE(sqn, rtc, 2, false, frame)
			binary.BigEndian.PutUint32(edit[20:], 3<<29)
			binary.BigEndian.PutUint32(edit[24:], 6)
			binary.BigEndian.PutUint32(edit[32:], 5)
			binary.BigEndian.PutUint32(edit[36:], 0)
			binary.BigEndian.PutUint32(edit[92:], 0x8100)
			userPostGTA(t, m, mem, uar, sqn, edit)
			if mem.data[0x4007f] != 0 {
				t.Fatal("SET/JUMP activation failed")
			}
			mustCommand(t, m, 0x936, entryJump(0, root, group, target))
			before := bytes.Clone(frame)
			if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(frame, before) {
				t.Fatal("edit mutated caller packet")
			}
			deleteCounter := uint16(4)
			if reparse == 0 && mode.rtc == 0 {
				if len(link.tx) != 0 {
					t.Fatal("IGNORE unexpectedly reparsed new VLAN layout")
				}
				oldTag := bytes.Clone(downstream)
				binary.BigEndian.PutUint16(oldTag[1:], 4)
				binary.BigEndian.PutUint16(oldTag[118:], 0x88b5)
				userPostGTA(t, m, mem, uar, sqn, oldTag)
				if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
					t.Fatal(err)
				}
				deleteCounter = 6
			}
			want := bytes.Clone(frame)
			binary.BigEndian.PutUint16(want[12:], 0x8100)
			if len(link.tx) != 1 || !bytes.Equal(link.tx[0], want) {
				t.Fatal("reparsed SELECT failed or SET changed non-target bytes")
			}
			userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, deleteCounter, true, frame))
			if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 1 {
				t.Fatal("deleted edit continued forwarding")
			}
		})
	}
}

func TestHWSEtherTypeDescriptorValidation(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := hwsRequest(uid, hwsSTC, 0, 144)
	in[12], in[33] = 2, 0xb
	id := mustCommand(t, m, 0xa00, in)
	valid := etherTypeSTC(uid, id, 1, 2)
	mustCommand(t, m, 0xa01, valid)
	q := hwsRequest(uid, hwsSTC, id, 16)
	binary.BigEndian.PutUint32(q[12:], 1)
	before := ownerStatus(t, m, 0xa02, q, 144, 0)
	for _, at := range []int{32, 34, 48, 49, 50, 51, 52, 55, 56, 63} {
		bad := bytes.Clone(valid)
		bad[at] ^= 1
		ownerStatus(t, m, 0xa01, bad, 16, 3)
		after := ownerStatus(t, m, 0xa02, q, 144, 0)
		if !bytes.Equal(before, after) {
			t.Fatalf("invalid byte %d changed descriptor", at)
		}
	}
	other := bytes.Clone(valid)
	binary.BigEndian.PutUint16(other[2:], steeringUID(t, m))
	ownerStatus(t, m, 0xa01, other, 16, 3)
}

func TestHWSQueuedEditValidationRecoveryAndDrop(t *testing.T) {
	for _, at := range []int{20, 36, 88, 92} {
		t.Run(string(rune('a'+at)), func(t *testing.T) {
			m, mem, link, uid, uar, sqn, rtc, target, root, group := userEntryFixture(t)
			// Static RTC mode must also preserve queue atomicity and DROP.
			create := hwsRequest(uid, hwsRTC, 0, 144)
			copy(create[16:], m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[:])
			create[32] = 0x10
			rtc = mustCommand(t, m, 0xa00, create)
			mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtc))
			sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:36])
			mustCommand(t, m, 0xa01, etherTypeSTC(uid, sid, 5, 0))
			mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x83, 3, 0))
			frame := ethernetFrame()
			before := bytes.Clone(frame)
			valid := gtaWQE(sqn, rtc, 0, false, frame)
			binary.BigEndian.PutUint32(valid[20:], 3<<29)
			binary.BigEndian.PutUint32(valid[24:], 6)
			binary.BigEndian.PutUint32(valid[32:], 5)
			binary.BigEndian.PutUint32(valid[36:], 0)
			binary.BigEndian.PutUint32(valid[92:], 0x88b5)
			bad := bytes.Clone(valid)
			bad[at] ^= 0x80
			userPostGTA(t, m, mem, uar, sqn, bad)
			if mem.data[0x4003f] != 0xd0 || len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 0 {
				t.Fatal("malformed edit succeeded or installed a rule")
			}
			resetGTAQueue(t, m, sqn)
			userPostGTA(t, m, mem, uar, sqn, valid)
			if mem.data[0x4007f] != 0 {
				t.Fatal("valid edit did not recover")
			}
			ownerStatus(t, m, 0xa01, etherTypeSTC(uid, sid, 5, 0), 16, 6)
			ownerStatus(t, m, 0xa01, stcModify(uid, sid, 6, 0x86, 3, 0), 16, 6)
			mustCommand(t, m, 0x936, entryJump(0, root, group, target))
			for i := 0; i < 2; i++ {
				if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
					t.Fatal(err)
				}
			}
			if len(link.tx) != 0 || !bytes.Equal(frame, before) {
				t.Fatal("edited DROP leaked or mutated a packet")
			}
			userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 2, true, frame))
			mustCommand(t, m, 0xa01, etherTypeSTC(uid, sid, 5, 0))
			mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x86, 3, 0))
		})
	}
}
