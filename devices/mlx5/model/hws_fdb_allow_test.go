// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestExperimentalFDBAllowManagerReceive(t *testing.T) {
	for _, direction := range []byte{0xa, 0xb, 0xc} {
		t.Run(map[byte]string{0xa: "rx", 0xb: "tx", 0xc: "unified"}[direction], func(t *testing.T) {
			m, mem, _, uid, pd, _, _, rq, _ := ownedReceiveFixture(t)
			sqn := uint32(1)
			uar := get32(m.objects[resourceKey{0x904, sqn}].context[48:], "wq", "uar_page")
			in := rtcRequest(t, m, uid, direction)
			binary.BigEndian.PutUint32(in[32:], pd)
			st := hwsRequest(uid, hwsSTC, 0, 144)
			st[12], st[33] = 3, direction
			stc := mustCommand(t, m, 0xa00, st)
			binary.BigEndian.PutUint32(in[48:], stc)
			for i, pos := range []byte{0, 3, 5, 6, 7} {
				action := byte(0)
				if i == 1 {
					action = 0x84
				}
				mustCommand(t, m, 0xa01, stcModify(uid, stc, uint32(i), action, pos, 0))
			}
			rtc := mustCommand(t, m, 0xa00, in)
			table := graphTable(t, m, uid, 1, true)
			rx, tx := uint32(0), rtc
			if direction == 0xa {
				rx, tx = rtc, 0
			}
			if direction == 0xc {
				rx, tx = rtc, rtc
			}
			mustCommand(t, m, 0x93c, rtcBind(uid, table, rx, tx))
			root, group := ownedTable(t, m, 0, 4, 0)
			gtaRoot(t, m, root)
			mustCommand(t, m, 0x936, entryJump(0, root, group, table))
			frame := ethernetFrame()
			userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 0, false, frame))
			source := uint16(0)
			if direction == 0xa {
				source = 0xffff
			}
			receive := func() {
				t.Helper()
				if _, err := m.forwardSwitch(switchPacket{source: source, frame: frame}); err != nil {
					t.Fatal(err)
				}
			}
			receive()
			if m.objects[resourceKey{0x908, rq}].consumer != 1 || !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) || !bytes.Equal(mem.data[0x64000:0x64000+len(frame)-6], frame[6:]) {
				t.Fatal("FDB ALLOW did not deliver unchanged bytes to manager receive")
			}
			other := steeringUID(t, m)
			ownerStatus(t, m, 0xa01, stcModify(other, stc, 1, 0x84, 3, 0), 16, 3)
			userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 2, true, frame))
			copy(mem.data[0x52010:0x52020], mem.data[0x52000:0x52010])
			binary.BigEndian.PutUint32(mem.data[0x32000:], 2)
			receive()
			if m.objects[resourceKey{0x908, rq}].consumer != 1 {
				t.Fatal("deleted rule delivered")
			}
			userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 4, false, frame))
			revoke := steeringRequest(0, 64)
			revoke[16] = 4
			binary.BigEndian.PutUint32(revoke[20:], root)
			mustCommand(t, m, 0x938, revoke)
			receive()
			if m.objects[resourceKey{0x908, rq}].consumer != 1 {
				t.Fatal("revoked entry delivered")
			}
		})
	}
}

func TestExperimentalFDBAllowRejectsParameters(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for _, direction := range []byte{0xa, 0xb, 0xc} {
		in := hwsRequest(uid, hwsSTC, 0, 144)
		in[33] = direction
		id := mustCommand(t, m, 0xa00, in)
		for _, bad := range [][]byte{stcModify(uid, id, 0, 0x84, 5, 0), stcModify(uid, id, 0, 0x84, 3, 1)} {
			ownerStatus(t, m, 0xa01, bad, 16, 3)
		}
	}
}

func TestExperimentalUnifiedAllowMetadataReceive(t *testing.T) {
	for _, selector := range []byte{148, 28} {
		t.Run(map[byte]string{148: "C0", 28: "GVMI"}[selector], func(t *testing.T) {
			m, mem, _, uid, _, _, _, rq, _ := ownedReceiveFixture(t)
			sqn := uint32(1)
			uar := get32(m.objects[resourceKey{0x904, sqn}].context[48:], "wq", "uar_page")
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
					a = 0x84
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

			// Three posted receive slots use the same registered buffer, allowing exact
			// delivery counts without accidental no-buffer drops hiding misrouting.
			for i := 1; i < 3; i++ {
				copy(mem.data[0x52000+i*16:0x52010+i*16], mem.data[0x52000:0x52010])
			}
			binary.BigEndian.PutUint32(mem.data[0x32000:], 3)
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
				binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
			}
			userPostGTA(t, m, mem, uar, sqn, metadataWQE(sqn, rtc, 0, false, values[0]))
			forward(ports[0])
			forward(ports[1])
			if m.objects[resourceKey{0x908, rq}].consumer != 1 || !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) {
				t.Fatal("uplink unified rule lost source metadata")
			}
			userPostGTA(t, m, mem, uar, sqn, metadataWQE(sqn, rtc, 2, false, values[1]))
			forward(ports[1])
			if m.objects[resourceKey{0x908, rq}].consumer != 2 || !bytes.Equal(mem.data[0x64000:0x64000+len(frame)-6], frame[6:]) {
				t.Fatal("second direction did not use unified RTC")
			}
			userPostGTA(t, m, mem, uar, sqn, metadataWQE(sqn, rtc, 4, true, values[0]))
			forward(ports[0])
			forward(ports[1])
			if m.objects[resourceKey{0x908, rq}].consumer != 3 {
				t.Fatal("unified deletion corrupted other direction")
			}
		})
	}
}
