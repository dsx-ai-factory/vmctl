// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestHWSUplinkSentinelQueuedMetadataBothDirections(t *testing.T) {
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
				request := stcModify(uid, sid, uint32(i), a, pos, 0)
				if a == 0x86 {
					binary.BigEndian.PutUint16(request[48:], uint16(get(m.caps[:], "cmd_hca_cap", "vhca_id")))
					binary.BigEndian.PutUint16(request[50:], 0xffff)
				}
				mustCommand(t, m, 0xa01, request)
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
