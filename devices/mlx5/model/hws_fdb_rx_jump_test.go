// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// A represented SF enters the unified chain on its TX side. Only the explicit
// FDB_RX jump changes that direction; source metadata must remain the SF's.
func TestHWSFDBRXJumpQueued(t *testing.T) {
	for _, action := range []byte{0x82, 0x87} {
		t.Run(map[byte]string{0x82: "ordinary", 0x87: "explicitRX"}[action], func(t *testing.T) {
			m, mem, _, uid, pd, _, _, _, tir := ownedReceiveFixture(t)
			sq := uint32(1)
			uar := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "uar_page")
			rx, _ := fdbTIRGraph(t, m, uid, pd, 0xa, tir)
			tx, _ := fdbTIRGraph(t, m, uid, pd, 0xb, 0)
			dst := graphTable(t, m, uid, 1, true)
			mustCommand(t, m, 0x93c, rtcBind(uid, dst, rx, tx))
			// An empty RX table follows its miss, exercising direction across misses.
			middle := graphTable(t, m, uid, 1, true)
			mustCommand(t, m, 0x93c, missModify(uid, middle, 1, dst, 0, 0))
			in := rtcRequest(t, m, uid, 0xc)
			binary.BigEndian.PutUint32(in[32:], pd)
			si := hwsRequest(uid, hwsSTC, 0, 144)
			si[12] = 3
			si[33] = 0xc
			stc := mustCommand(t, m, 0xa00, si)
			binary.BigEndian.PutUint32(in[48:], stc)
			for i, pos := range []byte{0, 3, 5, 6, 7} {
				a := byte(0)
				target := uint32(0)
				if i == 1 {
					a = action
					target = middle
				}
				mustCommand(t, m, 0xa01, stcModify(uid, stc, uint32(i), a, pos, target))
			}
			rtc := mustCommand(t, m, 0xa00, in)
			src := graphTable(t, m, uid, 1, true)
			mustCommand(t, m, 0x93c, rtcBind(uid, src, rtc, rtc))
			// Reconstruct the captured SF-origin neighbor advertisement shape:
			// Ethernet + IPv6 + 32-byte NA, rather than a TCP/UDP surrogate.
			frame := make([]byte, 86)
			copy(frame[:6], []byte{0x52, 0x54, 0, 0x30, 0, 1})
			copy(frame[6:12], []byte{2, 0x36, 0x63, 0x8d, 0x0c, 0x22})
			binary.BigEndian.PutUint16(frame[12:], 0x86dd)
			frame[14] = 0x60
			binary.BigEndian.PutUint16(frame[18:], 32)
			frame[20] = 58
			frame[21] = 255
			frame[22] = 0xfe
			frame[23] = 0x80
			frame[38] = 0xfe
			frame[39] = 0x80
			frame[54] = 136
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rx, 0, false, frame))
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, tx, 2, false, frame))
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, false, frame))
			match := packetMatch(frame)
			set(match[64:], "fte_match_set_misc", "source_port", 0x803e)
			binary.BigEndian.PutUint32(match[232:], 0xabcdef12)
			p := flowPacket{frame: frame, registerA: 7, registerB: 9, flowTag: 11}
			hit, result, end, lookupErr := m.walkPacketFlowResult(src, match, nil, &p)
			if lookupErr != nil {
				t.Fatal(lookupErr)
			}
			if hit == nil || end != flowHit {
				t.Fatalf("no terminal hit: %v", end)
			}
			if action == 0x87 && (hit.kind != 2 || hit.destination != tir || !p.fdbRX) {
				t.Fatalf("RX jump selected %+v", hit)
			}
			if action == 0x82 && (hit.kind == 2 || p.fdbRX) {
				t.Fatal("ordinary jump changed direction")
			}
			if result != match || p.registerA != 7 || p.registerB != 9 || p.flowTag != 11 {
				t.Fatal("direction transition changed metadata")
			}
			fresh := flowPacket{frame: frame}
			freshHit, _, _, lookupErr := m.walkPacketFlowResult(dst, match, nil, &fresh)
			if lookupErr != nil {
				t.Fatal(lookupErr)
			}
			if freshHit == nil || freshHit.kind == 2 || fresh.fdbRX {
				t.Fatal("RX direction leaked into another packet")
			}
			if action == 0x87 {
				root, group := ownedTable(t, m, 0, 4, 0)
				gtaRoot(t, m, root)
				mustCommand(t, m, 0x936, entryJump(0, root, group, src))
				before := m.cqs[1].producer
				consumed, err := m.forwardSwitch(switchPacket{source: 0x803e, frame: frame, registerB: 9, flowTag: 11})
				if err != nil {
					t.Fatal(err)
				}
				if !consumed || m.cqs[1].producer != before+1 || !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) || !bytes.Equal(mem.data[0x64000:0x64000+len(frame)-6], frame[6:]) {
					t.Fatal("SF NA did not reach registered RX DMA/CQ")
				}
				if hit, _, end, lookupErr := m.walkFlowResult(src, match, nil); lookupErr == nil || hit != nil || end != flowInvalid {
					t.Logf("lookup diagnostic: %v", lookupErr)
					t.Fatal("read-only walker executed direction action")
				}
				destroy := make([]byte, 64)
				binary.BigEndian.PutUint16(destroy[2:], uid)
				destroy[16] = 4
				binary.BigEndian.PutUint32(destroy[20:], middle)
				assertDestroyReference(t, m, 0x931, destroy)
			}
		})
	}
}

func TestHWSFDBRXJumpValidation(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	foreign := steeringUID(t, m)
	target := graphTable(t, m, uid, 1, true)
	foreignTarget := graphTable(t, m, foreign, 1, true)
	ordinary := graphTable(t, m, uid, 1, false)
	for _, domain := range []byte{0, 1, 0xa, 0xb, 0xc} {
		si := hwsRequest(uid, hwsSTC, 0, 144)
		si[33] = domain
		stc := mustCommand(t, m, 0xa00, si)
		in := stcModify(uid, stc, 0, 0x87, 3, target)
		expected := byte(0)
		if domain < 0xa {
			expected = 3
		}
		if out := firmware(t, m, 0xa01, in, 16); out[0] != expected {
			t.Fatalf("domain %x: %x", domain, out)
		}
		if expected != 0 {
			continue
		}
		before := m.hwsLeaves[resourceKey{hwsSTC, stc}].context
		for _, bad := range []uint32{foreignTarget, ordinary, 0xffffff} {
			in := stcModify(uid, stc, 0, 0x87, 3, bad)
			if out := firmware(t, m, 0xa01, in, 16); out[0] != 3 {
				t.Fatalf("target %x: %x", bad, out)
			}
		}
		for _, offset := range []int{48, 52, 55} {
			in := stcModify(uid, stc, 0, 0x87, 3, target)
			in[offset] = 1
			if out := firmware(t, m, 0xa01, in, 16); out[0] != 3 {
				t.Fatalf("reserved %d: %x", offset, out)
			}
		}
		in = stcModify(uid, stc, 0, 0x87, 6, target)
		if out := firmware(t, m, 0xa01, in, 16); out[0] != 3 {
			t.Fatal("non-HIT accepted")
		}
		if before != m.hwsLeaves[resourceKey{hwsSTC, stc}].context {
			t.Fatal("rejected update mutated STC")
		}
	}
}
