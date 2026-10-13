// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func fdbTIRGraph(t *testing.T, m *Model, uid uint16, pd uint32, domain byte, dest uint32) (uint32, uint32) {
	t.Helper()
	in := rtcRequest(t, m, uid, domain)
	binary.BigEndian.PutUint32(in[32:], pd)
	si := hwsRequest(uid, hwsSTC, 0, 144)
	si[12] = 3
	si[33] = domain
	sid := mustCommand(t, m, 0xa00, si)
	binary.BigEndian.PutUint32(in[48:], sid)
	for i, pos := range []byte{0, 3, 5, 6, 7} {
		action := byte(0)
		value := uint32(0)
		if i == 1 {
			action = 0x81
			value = dest
			if domain == 0xb {
				action = 0x86
				value = 0
			}
		}
		mustCommand(t, m, 0xa01, stcModify(uid, sid, uint32(i), action, pos, value))
	}
	return mustCommand(t, m, 0xa00, in), sid
}
func TestHWSFDBTIRQueuedDelivery(t *testing.T) {
	for _, hairpin := range []bool{false, true} {
		t.Run(map[bool]string{false: "registered", true: "hairpin"}[hairpin], func(t *testing.T) {
			m, mem, link, uid, pd, _, _, normal, tir := ownedReceiveFixture(t)
			sq := uint32(1)
			uar := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "uar_page")
			var hpSQ, hpRQ uint32
			if hairpin {
				hpSQ, hpRQ = makeHairpinPair(t, m, uid, 16, 0)
				rid, _ := rssTable(t, m, uid, hpRQ, hpRQ)
				tir = mustCommand(t, m, 0x900, rssInput(uid, rid))
			}
			rtc, stc := fdbTIRGraph(t, m, uid, pd, 0xa, tir)
			counter := mustCommand(t, m, 0x939, steeringRequest(0, 16))
			txrtc, _ := fdbTIRGraph(t, m, uid, pd, 0xb, 0)
			capture, err := hex.DecodeString("0a01000200000040000001000000000b0000000000000001000000000000000000000381000000000000000000000000000000270000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000000")
			if err != nil {
				t.Fatal(err)
			}
			binary.BigEndian.PutUint16(capture[2:], uid)
			binary.BigEndian.PutUint32(capture[8:], stc)
			binary.BigEndian.PutUint32(capture[12:], 1)
			binary.BigEndian.PutUint32(capture[48:], tir)
			mustCommand(t, m, 0xa01, capture)
			// Copy C1 to B in the same actual queued FDB rule.
			copySTC := stcModify(uid, stc, 5, 5, 6, 0)
			copy(copySTC[48:], []byte{0x30, 0x52, 0, 0, 0, 0x50, 0, 0})
			mustCommand(t, m, 0xa01, copySTC)
			target := graphTable(t, m, uid, 1, true)
			mustCommand(t, m, 0x93c, rtcBind(uid, target, rtc, txrtc))
			root, group := ownedTable(t, m, 0, 4, 0)
			gtaRoot(t, m, root)
			ruleCounter := append(entryJump(0, root, group, target), make([]byte, 8)...)
			set(ruleCounter[64:], "flow_context", "action", 12)
			set(ruleCounter[64:], "flow_context", "flow_counter_list_size", 1)
			binary.BigEndian.PutUint32(ruleCounter[840:], counter)
			mustCommand(t, m, 0x936, ruleCounter)
			// Empty NIC root would drop every packet if explicit FDB TIR were
			// accidentally rerouted through the manager's NIC table.
			revokeNIC := make([]byte, 64)
			binary.BigEndian.PutUint32(revokeNIC[20:], m.rootTable)
			mustCommand(t, m, 0x938, revokeNIC)
			frame := ethernetFrame()
			w := gtaWQE(sq, rtc, 0, false, frame)
			binary.BigEndian.PutUint32(w[20:], 3<<29)
			binary.BigEndian.PutUint32(w[32:], 5)
			clear(w[36:40])
			userPostGTA(t, m, mem, uar, sq, w)
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, txrtc, 2, false, frame))
			var meta [32]byte
			binary.BigEndian.PutUint32(meta[24:], 0xdeadbeef)
			packet := switchPacket{source: 0xffff, frame: frame, metadata: &meta, registerB: 0x12345678}
			before := m.cqs[1].producer
			if _, err := m.forwardSwitch(packet); err != nil {
				t.Fatal(err)
			}
			// The next receive has no buffer (or its single hairpin slot is
			// full). It is consumed once, counted once, and publishes no CQE.
			producerAfter := m.cqs[1].producer
			if _, err := m.forwardSwitch(packet); err != nil {
				t.Fatal(err)
			}
			if m.cqs[1].producer != producerAfter {
				t.Fatal("full receive published CQE")
			}
			if m.flowCounters[counter].packets != 2 || m.flowCounters[counter].octets != 2*uint64(len(frame)) {
				t.Fatal("FDB TIR counter not committed exactly once")
			}
			if hairpin {
				pending := m.objects[resourceKey{0x904, hpSQ}].hairpinPackets
				if len(pending) != 1 || pending[0].registerB != 0xdeadbeef || binary.BigEndian.Uint32(pending[0].match[232:]) != 0xdeadbeef {
					t.Fatal("FDB metadata lost before hairpin")
				}
				if m.cqs[1].producer != before || m.objects[resourceKey{0x908, normal}].consumer != 0 {
					t.Fatal("explicit hairpin TIR incorrectly traversed NIC root")
				}
				// Kernel NIC_TX metadata edit runs before the return to FDB.
				tx, tg := ownedTable(t, m, 0, 1, 0)
				edit := metadataAlloc(0, 0, 0xabcdef12)
				edit[12] = 1
				binary.BigEndian.PutUint16(edit[16:], 0x1053)
				eid := mustCommand(t, m, 0x940, edit)
				rule := steeringRequest(0, 832)
				rule[16] = 1
				binary.BigEndian.PutUint32(rule[20:], tx)
				set(rule[64:], "flow_context", "group_id", uint64(tg))
				set(rule[64:], "flow_context", "action", 0x41)
				set(rule[64:], "flow_context", "modify_header_id", uint64(eid))
				mustCommand(t, m, 0x936, rule)
				tr := make([]byte, 64)
				tr[16] = 1
				binary.BigEndian.PutUint32(tr[20:], tx)
				mustCommand(t, m, 0x92f, tr)
				if !m.processHairpin(hpSQ, m.objects[resourceKey{0x904, hpSQ}]) {
					t.Fatal("hairpin not processed")
				}
				pendingFDB := m.pendingSwitchPackets()
				if len(pendingFDB) != 1 || pendingFDB[0].registerB != 0xdeadbeef || binary.BigEndian.Uint32(pendingFDB[0].queuedMetadata[20:]) != 0xabcdef12 {
					t.Fatal("TX/FDB handoff lost metadata")
				}
				if err := m.HandleEvents(); err != nil {
					t.Fatal(err)
				}
				if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
					t.Fatal("FDB hairpin did not return to wire")
				}
			} else {
				if m.cqs[1].producer != before+1 || binary.BigEndian.Uint32(mem.data[0x400a4:]) != 0xdeadbeef || !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) || !bytes.Equal(mem.data[0x64000:0x64036], frame[6:]) {
					t.Fatal("FDB direct receive missing bytes or B")
				}
			}
			// Rule deletion prevents both receive paths, independent of NIC root.
			binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, true, frame))
			before = m.cqs[1].producer
			if _, err := m.forwardSwitch(packet); err != nil {
				t.Fatal(err)
			}
			if m.cqs[1].producer != before || hairpin && len(m.objects[resourceKey{0x904, hpSQ}].hairpinPackets) != 0 {
				t.Fatal("deleted FDB rule still delivered")
			}
			if !hairpin {
				set(m.objects[resourceKey{0x908, normal}].context[48:], "wq", "pd", uint64(pd+1))
				binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
				bad := gtaWQE(sq, rtc, 6, false, frame)
				binary.BigEndian.PutUint32(bad[20:], 3<<29)
				binary.BigEndian.PutUint32(bad[32:], 5)
				clear(bad[36:40])
				userPostGTA(t, m, mem, uar, sq, bad)
				if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 0 {
					t.Fatal("FDB TIR accepted wrong-PD receive")
				}
				set(m.objects[resourceKey{0x908, normal}].context[48:], "wq", "pd", uint64(pd))
			}
			for _, domain := range []byte{1, 0xb, 0xc} {
				in := hwsRequest(uid, hwsSTC, 0, 144)
				in[33] = domain
				id := mustCommand(t, m, 0xa00, in)
				ownerStatus(t, m, 0xa01, stcModify(uid, id, 0, 0x81, 3, tir), 16, 3)
			}
			m.objects[resourceKey{0x900, tir}].owner++
			ownerStatus(t, m, 0xa01, stcModify(uid, stc, 1, 0x81, 3, tir), 16, 3)
			m.objects[resourceKey{0x900, tir}].owner--
		})
	}
}
