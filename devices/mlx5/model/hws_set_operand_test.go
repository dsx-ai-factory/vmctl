// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"os"
	"testing"
)

func TestHWSSETCapturedRuntimeOperand(t *testing.T) {
	for _, value := range []uint32{0, 1, 15, 0x81234567, 0xffffffff} {
		t.Run(fmt.Sprintf("%08x", value), func(t *testing.T) {
			m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
			// Captured RTC26/27 use the unified FDB domain, with an empty
			// SELECT definer. Keep that domain and the actual combo3 operands.
			pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
			ri := rtcRequest(t, m, uid, 0xc)
			binary.BigEndian.PutUint32(ri[32:], pd)
			si := hwsRequest(uid, hwsSTC, 0, 144)
			si[12], si[33] = 3, 0xc
			stc := mustCommand(t, m, 0xa00, si)
			binary.BigEndian.PutUint32(ri[48:], stc)
			for i, pos := range []byte{0, 3, 5, 6, 7} {
				action := byte(0)
				if i == 1 {
					action = 0x86
				}
				mustCommand(t, m, 0xa01, stcModify(uid, stc, uint32(i), action, pos, 0))
			}
			rtc = mustCommand(t, m, 0xa00, ri)
			mustCommand(t, m, 0x93c, rtcBind(uid, target, rtc, rtc))
			next := graphTable(t, m, uid, 2, false)
			gr := steeringRequest(uid, 1024)
			gr[16], gr[63] = 4, 8
			binary.BigEndian.PutUint32(gr[20:], next)
			binary.BigEndian.PutUint32(gr[64+216:], 0xffffffff)
			gid := mustCommand(t, m, 0x933, gr)
			rule := entryJump(uid, next, gid, 0)
			binary.BigEndian.PutUint32(rule[832:], 0xffff)
			binary.BigEndian.PutUint32(section(rule[64:], "flow_context", "match_value")[216:], value)
			counter := mustCommand(t, m, 0x939, resourceIn(uid, 0))
			rule = append(rule, make([]byte, 8)...)
			set(rule[64:], "flow_context", "action", 12)
			set(rule[64:], "flow_context", "flow_counter_list_size", 1)
			binary.BigEndian.PutUint32(rule[840:], counter)
			mustCommand(t, m, 0x936, rule)
			st, err := os.ReadFile("testdata/metadata-set-stc-54.bin")
			if err != nil {
				t.Fatal(err)
			}
			if len(st) != 144 || !bytes.Equal(st[48:56], []byte{0x10, 0x56, 0, 0, 255, 255, 255, 255}) {
				t.Fatal("capture shape")
			}
			binary.BigEndian.PutUint16(st[2:], uid)
			binary.BigEndian.PutUint32(st[8:], stc)
			binary.BigEndian.PutUint32(st[12:], 6)
			mustCommand(t, m, 0xa01, st)
			mustCommand(t, m, 0xa01, stcModify(uid, stc, 5, 0x82, 3, next))
			w, err := os.ReadFile("testdata/metadata-set-wqe-54.bin")
			if err != nil {
				t.Fatal(err)
			}
			if len(w) != 128 || binary.BigEndian.Uint32(w[92:]) != 1 {
				t.Fatal("captured runtime")
			}
			binary.BigEndian.PutUint16(w[1:], 0)
			binary.BigEndian.PutUint32(w[4:], sq<<8|8)
			binary.BigEndian.PutUint32(w[12:], rtc)
			for i, n := range []uint32{3 << 29, 5, 2, 6, 0} {
				binary.BigEndian.PutUint32(w[20+i*4:], n)
			}
			binary.BigEndian.PutUint32(w[92:], value)
			userPostGTA(t, m, mem, uar, sq, w)
			if mem.data[0x4003f]>>4 == 0xd {
				t.Fatal("captured SET rejected")
			}
			mustCommand(t, m, 0x936, entryJump(0, root, group, target))
			var metadata [32]byte
			binary.BigEndian.PutUint32(metadata[8:], 0xdeadbeef)
			packet := switchPacket{frame: ethernetFrame(), metadata: &metadata, registerB: 0xfedcba98, flowTag: 0x123456}
			if _, err := m.forwardSwitch(packet); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 1 || m.flowCounters[counter].packets != 1 {
				t.Fatalf("runtime%08x failed downstreamC5match", value)
			}
			// Replacement changes only runtime data, never the immutable STC template.
			binary.BigEndian.PutUint16(w[1:], 2)
			binary.BigEndian.PutUint32(w[92:], value^1)
			userPostGTA(t, m, mem, uar, sq, w)
			if _, err := m.forwardSwitch(packet); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 1 || m.flowCounters[counter].packets != 1 {
				t.Fatal("changed runtime did not miss")
			}
			q := hwsRequest(uid, hwsSTC, stc, 16)
			binary.BigEndian.PutUint32(q[12:], 6)
			out := ownerStatus(t, m, 0xa02, q, 144, 0)
			if !bytes.Equal(out[48:56], st[48:56]) {
				t.Fatal("runtime overwrote descriptor")
			}
		})
	}
}
