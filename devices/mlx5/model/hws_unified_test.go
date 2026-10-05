// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestHWSUnifiedLiveSTCAndReferenceDomains(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := hwsRequest(uid, hwsSTC, 0, 144)
	in[12] = 7
	in[33] = 0xc
	sid := mustCommand(t, m, 0xa00, in)
	out := ownerStatus(t, m, 0xa02, hwsRequest(uid, hwsSTC, sid, 16), 144, 0)
	if out[33] != 0xc {
		t.Fatal("unified domain rewritten")
	}
	rtc := rtcRequest(t, m, uid, 0xc)
	rid := mustCommand(t, m, 0xa00, rtc)
	table := graphTable(t, m, uid, 1, true)
	mustCommand(t, m, 0x93c, rtcBind(uid, table, rid, rid))
	for _, refs := range [][2]uint32{{rid, 0}, {0, rid}} {
		ownerStatus(t, m, 0x93c, rtcBind(uid, table, refs[0], refs[1]), 16, 3)
	}
	rx := mustCommand(t, m, 0xa00, rtcRequest(t, m, uid, 0xa))
	ownerStatus(t, m, 0x93c, rtcBind(uid, table, rx, rid), 16, 3)
	if m.tables[table].rtcs != [2]uint32{rid, rid} {
		t.Fatal("failed binding changed graph")
	}
	bad := append([]byte(nil), rtc...)
	bad[41] = 0xa
	ownerStatus(t, m, 0xa00, bad, 16, 3)
	other := steeringUID(t, m)
	bad = append([]byte(nil), rtc...)
	binary.BigEndian.PutUint16(bad[2:], other)
	ownerStatus(t, m, 0xa00, bad, 16, 3)
	assertDestroyReference(t, m, 0xa03, hwsRequest(uid, hwsRTC, rid, 16))
}

func TestHWSUnifiedQueuedMetadataBothDirections(t *testing.T) {
	for _, selector := range []byte{148, 28} {
		t.Run(map[byte]string{148: "C0", 28: "GVMI"}[selector], func(t *testing.T) {
			m, mem, uid, uar, _, sqn, _ := devxQueueFixture(t)
			m.embedded = true
			m.hostFunctions = &hostFunctions{total: 0, peers: &hostFunctionPeers{remote: &hostFunctionPeers{role: "host"}}}
			in := rtcRequest(t, m, uid, 0xc)
			binary.BigEndian.PutUint32(in[32:], get32(m.objects[resourceKey{0x904, sqn}].context[48:], "wq", "pd"))
			stc := hwsRequest(uid, hwsSTC, 0, 144)
			stc[12] = 3
			stc[33] = 0xc
			sid := mustCommand(t, m, 0xa00, stc)
			binary.BigEndian.PutUint32(in[48:], sid)
			for i, pos := range []byte{0, 3, 5, 6, 7} {
				a := byte(0)
				if i == 1 {
					a = 0x86
				}
				mustCommand(t, m, 0xa01, stcModify(uid, sid, uint32(i), a, pos, 0))
			}
			def := hwsRequest(uid, hwsDefiner, 0, 144)
			def[35] = 61
			def[51] = selector
			mask := uint32(0xffffffff)
			if selector == 28 {
				mask = 0xffff
			}
			binary.BigEndian.PutUint32(def[132:], mask)
			did := mustCommand(t, m, 0xa00, def)
			binary.BigEndian.PutUint32(in[44:], did)
			rtc := mustCommand(t, m, 0xa00, in)
			target := graphTable(t, m, uid, 1, true)
			mustCommand(t, m, 0x93c, rtcBind(uid, target, rtc, rtc))
			root, group := ownedTable(t, m, 0, 4, 0)
			gtaRoot(t, m, root)
			mustCommand(t, m, 0x936, entryJump(0, root, group, target))
			link := &testLink{}
			m.SetPacketLink(link)
			ports := []uint16{0xffff, 0}
			values := []uint32{0x12345678, 0xabcdef12}
			for i, port := range ports {
				tab, grp := ingressTable(t, m, port, 0)
				header := metadataAlloc(0, 0, values[i])
				header[12] = 3
				hid := mustCommand(t, m, 0x940, header)
				mustCommand(t, m, 0x936, ingressRule(port, tab, grp, 0x41, hid))
				ingressRoot(t, m, port, tab)
			}
			if selector == 28 {
				values = []uint32{0, 1}
			}
			frame := ethernetFrame()
			forward := func(port uint16) {
				t.Helper()
				if _, err := m.forwardSwitch(switchPacket{source: port, frame: frame}); err != nil {
					t.Fatal(err)
				}
			}
			userPostGTA(t, m, mem, uar, sqn, metadataWQE(sqn, rtc, 0, false, values[0]))
			forward(ports[0])
			forward(ports[1])
			if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
				t.Fatal("uplink unified rule lost source metadata")
			}
			userPostGTA(t, m, mem, uar, sqn, metadataWQE(sqn, rtc, 2, false, values[1]))
			forward(ports[1])
			if len(link.tx) != 2 || !bytes.Equal(link.tx[1], frame) {
				t.Fatal("second direction did not use unified RTC")
			}
			userPostGTA(t, m, mem, uar, sqn, metadataWQE(sqn, rtc, 4, true, values[0]))
			forward(ports[0])
			forward(ports[1])
			if len(link.tx) != 3 {
				t.Fatal("unified deletion corrupted other direction")
			}
		})
	}
}
