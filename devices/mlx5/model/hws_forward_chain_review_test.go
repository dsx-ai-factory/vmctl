// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
)

func TestHWSForwardChainReviewQueued(t *testing.T) {
	for _, tcp := range []bool{false, true} {
		t.Run(fmt.Sprint(tcp), func(t *testing.T) {
			m, mem, link, uid, uar, sq, first, target, root, group := userEntryFixture(t)
			pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
			frame := patternUDP(t)
			if tcp {
				frame[23] = 6
				frame[46] = 0x50
			}
			patternReviewRepair(frame)
			before := bytes.Clone(frame)
			control := uint32(0xea00003c) | uint32(frame[23])<<16
			template := m.hwsLeaves[resourceKey{hwsRTC, first}].context
			rtcs := []uint32{first}
			tables := []uint32{target}
			stcs := []uint32{binary.BigEndian.Uint32(template[32:36])}
			// Separate STC ranges for each programmed stage, plus a terminal metadata
			// match gate. All packet edits below execute through queued HWS entries.
			for i := 1; i < 5; i++ {
				st := hwsRequest(uid, hwsSTC, 0, 144)
				st[12], st[33] = 3, 0xb
				sid := mustCommand(t, m, 0xa00, st)
				stcs = append(stcs, sid)
				for j, pos := range []byte{0, 3, 5, 6, 7} {
					action := byte(0)
					if j == 1 {
						action = 0x86
					}
					mustCommand(t, m, 0xa01, stcModify(uid, sid, uint32(j), action, pos, 0))
				}
				req := rtcRequest(t, m, uid, 0xb)
				binary.BigEndian.PutUint32(req[32:], pd)
				binary.BigEndian.PutUint32(req[48:], sid)
				if i == 4 {
					def := hwsRequest(uid, hwsDefiner, 0, 144)
					def[35] = 61
					// Definer DWs select C5/C2/C4/C0: verify all saved addresses, packing,
					// and ingress metadata survive the entire graph and its reparses.
					for j, selector := range []byte{145, 146, 144, 148} {
						def[51-j] = selector
						binary.BigEndian.PutUint32(def[132-j*4:], 0xffffffff)
					}
					binary.BigEndian.PutUint32(req[44:], mustCommand(t, m, 0xa00, def))
				}
				rid := mustCommand(t, m, 0xa00, req)
				rtcs = append(rtcs, rid)
				table := graphTable(t, m, uid, uint8(i+1), true)
				tables = append(tables, table)
				mustCommand(t, m, 0x93c, rtcBind(uid, table, 0, rid))
			}
			var index uint16
			post := func(w []byte) {
				t.Helper()
				binary.BigEndian.PutUint16(w[1:3], index)
				binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
				userPostGTA(t, m, mem, uar, sq, w)
				index += 2
			}
			patterns := [][]byte{firstPattern(t, uid), replacementPattern(uid), protocolPattern(uid), copyBackPattern(t, uid)}
			operands := [][]byte{make([]byte, 128), replacementArgs(), make([]byte, 64), copyBackArguments()}
			for i := 0; i < 4; i++ {
				pid := mustCommand(t, m, 0xa00, patterns[i])
				log := byte(0)
				if len(operands[i]) == 128 {
					log = 1
				}
				aid := mustCommand(t, m, 0xa00, argRequest(uid, pd, log))
				for offset := 0; offset < len(operands[i]); offset += 64 {
					w := argWQE(sq, aid+uint32(offset/64), 0, 0)
					copy(w[64:], operands[i][offset:offset+64])
					post(w)
				}
				st := stcModify(uid, stcs[i], 5, 0x0e, 6, pid)
				binary.BigEndian.PutUint32(st[52:], aid)
				if i == 1 || i == 2 {
					st[32] = 2
				}
				mustCommand(t, m, 0xa01, st)
				mustCommand(t, m, 0xa01, stcModify(uid, stcs[i], 6, 0x82, 3, tables[i+1]))
				w := gtaWQE(sq, rtcs[i], 0, false, frame)
				binary.BigEndian.PutUint32(w[20:], 3<<29)
				binary.BigEndian.PutUint32(w[24:], 6)
				binary.BigEndian.PutUint32(w[32:], 5)
				clear(w[36:40])
				post(w)
			}
			gate := gtaWQE(sq, rtcs[4], 0, false, frame)
			clear(gate[96:])
			for i, v := range []uint32{0xc0000201, 0xc6336402, control, 0x12345678} {
				binary.BigEndian.PutUint32(gate[116-i*4:], v)
			}
			post(gate)
			mustCommand(t, m, 0x936, entryJump(0, root, group, target))
			var metadata [32]byte
			binary.BigEndian.PutUint32(metadata[28:], 0x12345678)
			forward := func() {
				t.Helper()
				if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame, metadata: &metadata}); err != nil {
					t.Fatal(err)
				}
			}
			forward()
			if len(link.tx) != 1 {
				t.Fatalf("queued chain packets%d", len(link.tx))
			}
			if !bytes.Equal(link.tx[0], copyBackExpected(t, frame)) || !bytes.Equal(frame, before) || copyBackTransportChecksum(link.tx[0]) != 0 {
				t.Fatal("four-stage final bytes or independent transport checksum")
			}
			// A wrong ingress metadata value cannot pass the terminal gate.
			metadata[28] ^= 1
			forward()
			metadata[28] ^= 1
			if len(link.tx) != 1 {
				t.Fatal("terminal metadata mismatch escaped")
			}
			// Removing the middle protocol stage revokes this graph's forwarding.
			post(gtaWQE(sq, rtcs[2], 0, true, frame))
			forward()
			if len(link.tx) != 1 {
				t.Fatal("deleted middle stage still forwarded")
			}
		})
	}
}
