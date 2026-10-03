// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
)

func TestHWSQueuedMetadataSetCopy(t *testing.T) {
	for _, field := range []uint16{0x53, 0x54, 0x55, 0x56, 0x57, 0x58} {
		for _, copyAction := range []bool{false, true} {
			t.Run(fmt.Sprintf("%x_copy%v", field, copyAction), func(t *testing.T) {
				m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
				frame := ethernetFrame()
				alloc := metadataAlloc(0, 0, 0x12345678)
				alloc[12] = 3
				sourceField := uint16(0x51)
				if copyAction && (field == 0x57 || field == 0x58) {
					sourceField = 0x57
					if field == 0x57 {
						sourceField = 0x58
					}
					alloc[15] = 2
					seed := make([]byte, 8)
					binary.BigEndian.PutUint16(seed, 0x1000|sourceField)
					binary.BigEndian.PutUint32(seed[4:], 0x12345678)
					alloc = append(alloc, seed...)
				}
				hid := mustCommand(t, m, 0x940, alloc)
				acl, ag := ingressTable(t, m, 0, 0)
				mustCommand(t, m, 0x936, ingressRule(0, acl, ag, 0x41, hid))
				ingressRoot(t, m, 0, acl)
				leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
				sid := binary.BigEndian.Uint32(leaf.context[32:])
				next := graphTable(t, m, uid, 2, true)
				def := hwsRequest(uid, hwsDefiner, 0, 144)
				def[35] = 61
				selector := map[uint16]byte{0x53: 146, 0x54: 147, 0x55: 144, 0x56: 145, 0x57: 142, 0x58: 143}[field]
				def[51] = selector
				def[50] = 148
				binary.BigEndian.PutUint32(def[132:], 0xffffffff)
				binary.BigEndian.PutUint32(def[128:], 0xffffffff)
				did := mustCommand(t, m, 0xa00, def)
				ri := hwsRequest(uid, hwsRTC, 0, 144)
				copy(ri[16:], leaf.context[:])
				binary.BigEndian.PutUint32(ri[44:], did)
				nextRTC := mustCommand(t, m, 0xa00, ri)
				mustCommand(t, m, 0x93c, rtcBind(uid, next, 0, nextRTC))
				st := stcModify(uid, sid, 5, 6, 6, 0)
				binary.BigEndian.PutUint16(st[48:], 0x1000|field)
				st[50], st[51] = 4, 12
				expected := uint32(0xabc0)
				value := uint32(0xabc)
				if copyAction {
					st[35] = 5
					binary.BigEndian.PutUint16(st[48:], 0x3000|sourceField)
					st[50] = 8
					binary.BigEndian.PutUint16(st[52:], field)
					st[54] = 4
					expected = 0x4560
					value = 0
				}
				mustCommand(t, m, 0xa01, st)
				mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x82, 3, next))
				down := gtaWQE(sq, nextRTC, 0, false, frame)
				clear(down[96:])
				binary.BigEndian.PutUint32(down[116:], expected)
				binary.BigEndian.PutUint32(down[112:], 0x12345678)
				userPostGTA(t, m, mem, uar, sq, down)
				edit := gtaWQE(sq, rtc, 2, false, frame)
				binary.BigEndian.PutUint32(edit[20:], 3<<29)
				binary.BigEndian.PutUint32(edit[24:], 6)
				binary.BigEndian.PutUint32(edit[32:], 5)
				clear(edit[36:40])
				binary.BigEndian.PutUint32(edit[92:], value)
				userPostGTA(t, m, mem, uar, sq, edit)
				mustCommand(t, m, 0x936, entryJump(0, root, group, target))
				if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
					t.Fatal(err)
				}
				if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
					t.Fatal("metadata edit did not drive downstream match")
				}
				userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, true, frame))
				if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
					t.Fatal(err)
				}
				if len(link.tx) != 1 {
					t.Fatal("deleted edit remained active")
				}
			})
		}
	}
}
func TestMetadataModificationValidationAndReparse(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := make([]byte, 32)
	binary.BigEndian.PutUint16(in[2:], uid)
	in[12] = 0
	in[15] = 2
	binary.BigEndian.PutUint16(in[16:], 0x1053)
	binary.BigEndian.PutUint32(in[20:], 0xabcdef12)
	binary.BigEndian.PutUint16(in[24:], 0x3053)
	in[26], in[27] = 4, 12
	binary.BigEndian.PutUint16(in[28:], 0x55)
	in[30] = 8
	id := mustCommand(t, m, 0x940, in)
	var match [512]byte
	binary.BigEndian.PutUint32(match[236:], 0x77777777)
	binary.BigEndian.PutUint32(match[220:], 0xffffffff)
	for _, a := range m.modifyHeaders[id].actions {
		a.apply(&match)
	}
	if binary.BigEndian.Uint32(match[228:]) != 0xabcdef12 || binary.BigEndian.Uint32(match[220:]) != 0xfffef1ff {
		t.Fatal("ordered partial COPY")
	}
	p := &flowPacket{frame: ethernetFrame()}
	if !p.refresh(&match) || binary.BigEndian.Uint32(match[220:]) != 0xfffef1ff || binary.BigEndian.Uint32(match[236:]) != 0x77777777 {
		t.Fatal("reparse cleared metadata")
	}
	for _, mutation := range []func([]byte){func(b []byte) { b[17] = 0x8f }, func(b []byte) { b[18] = 0xff }, func(b []byte) { b[26] = 31 }, func(b []byte) { b[28] = 0x80 }, func(b []byte) { b[31] = 1 }, func(b []byte) { b[12] = 2 }} {
		bad := bytes.Clone(in)
		mutation(bad)
		ownerStatus(t, m, 0x940, bad, 16, 3)
	}
	if len(m.modifyHeaders) != 1 {
		t.Fatal("invalid modification allocated state")
	}
}
func TestMetadataModificationCapabilityDomains(t *testing.T) {
	m, _ := sfManager(t)
	for _, group := range []uint16{7, 8} {
		in := make([]byte, 16)
		binary.BigEndian.PutUint16(in[6:], group*2+1)
		out := firmware(t, m, 0x100, in, 4112)
		if out[0] != 0 {
			t.Fatal("query failed")
		}
		if group == 7 {
			if out[16+0x20f]&0x34 != 0x34 || out[16+0x38f]&0x34 != 0x34 {
				t.Fatal("NIC domain claim")
			}
		} else if out[16+0x10f]&0x34 != 0x34 {
			t.Fatal("FDB claim")
		}
	}
}
