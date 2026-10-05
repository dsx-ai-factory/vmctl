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

func TestHWSHashResultFullC5(t *testing.T) {
	for _, mode := range []string{"full", "secondRTC", "CQretry"} {
		t.Run(mode, func(t *testing.T) {
			m, mem, link, sq, old, table := offsetFixture(t)
			original := m.hwsLeaves[resourceKey{hwsRTC, old}]
			stc := binary.BigEndian.Uint32(original.context[32:])
			did := binary.BigEndian.Uint32(original.context[28:])
			ri := hwsRequest(0, hwsRTC, 0, 144)
			copy(ri[16:], original.context[:])
			ri[39] = 0
			def := hwsRequest(0, hwsDefiner, 0, 144)
			copy(def[16:], m.hwsLeaves[resourceKey{hwsDefiner, did}].context[:])
			clear(def[16+32 : 16+56])
			clear(def[16+96:])
			def[16+35] = 145 // C5 in DW0, regular tag bytes20..23.
			binary.BigEndian.PutUint32(def[16+116:], 0xffffffff)
			masked := mustCommand(t, m, 0xa00, def)
			rtc := mustCommand(t, m, 0xa00, ri)
			mustCommand(t, m, 0x93c, rtcBind(0, table, 0, rtc))
			// Independent CRC vectors: DMAC tail1 hashes to7745c055;
			// a subsequent C5-only SELECT over that full value hashes4ed7b7b7.
			want := uint32(0x7745c055)
			if mode == "secondRTC" {
				want = 0x4ed7b7b7
			}
			next := graphTable(t, m, 0, 1, false)
			gr := steeringRequest(0, 1024)
			gr[16], gr[63] = 4, 8
			binary.BigEndian.PutUint32(gr[20:], next)
			binary.BigEndian.PutUint32(gr[64+216:], 0xffffffff)
			gid := mustCommand(t, m, 0x933, gr)
			rule := entryJump(0, next, gid, 0)
			binary.BigEndian.PutUint32(rule[832:], 0xffff)
			binary.BigEndian.PutUint32(section(rule[64:], "flow_context", "match_value")[216:], want)
			mustCommand(t, m, 0x936, rule)
			st, err := os.ReadFile("testdata/hash-full-copy-request-59.bin")
			if err != nil {
				t.Fatal(err)
			}
			binary.BigEndian.PutUint16(st[2:], 0)
			binary.BigEndian.PutUint32(st[8:], stc)
			binary.BigEndian.PutUint32(st[12:], 5)
			mustCommand(t, m, 0xa01, st)
			mustCommand(t, m, 0xa01, stcModify(0, stc, 7, 0x82, 3, next))
			hitSlot := uint32(7)
			var second uint32
			if mode == "secondRTC" {
				copy2 := bytes.Clone(ri)
				binary.BigEndian.PutUint32(copy2[44:], masked)
				binary.BigEndian.PutUint32(copy2[56:], 1)
				second = mustCommand(t, m, 0xa00, copy2)
				ft := graphTable(t, m, 0, 1, true)
				mustCommand(t, m, 0x93c, rtcBind(0, ft, 0, second))
				mustCommand(t, m, 0xa01, stcModify(0, stc, 6, 0x82, 3, ft))
				hitSlot = 6
			}
			makeWQE := func(rtc uint32, index uint16, hit uint32) []byte {
				w := offsetWQE(sq, rtc, index, 0, false)
				binary.BigEndian.PutUint32(w[20:], 3<<29)
				binary.BigEndian.PutUint32(w[24:], hit)
				binary.BigEndian.PutUint32(w[32:], 5)
				clear(w[36:40])
				return w
			}
			w := makeWQE(rtc, 0, hitSlot)
			if mode == "CQretry" {
				copy(mem.data[0x50000:], w)
				binary.BigEndian.PutUint32(mem.data[0x31004:], 2)
				mem.failWrite = 0x4003f
				var db [8]byte
				binary.BigEndian.PutUint32(db[4:], sq<<8|1)
				if err := m.Write(2<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
					t.Fatal(err)
				}
				if err := m.HandleEvents(); err == nil {
					t.Fatal("CQerrorhidden")
				}
				if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].indexed) != 0 {
					t.Fatal("earlyhashrule")
				}
				mem.failWrite = ^uint64(0)
				resetGTAQueue(t, m, sq)
			}
			postGTA(t, m, mem, sq, w)
			if second != 0 {
				postGTA(t, m, mem, sq, makeWQE(second, 2, 7))
			}
			var meta [32]byte
			binary.BigEndian.PutUint32(meta[8:], 0x81234567)
			binary.BigEndian.PutUint32(meta[24:], 0xfedcba98)
			binary.BigEndian.PutUint32(meta[28:], 0xaabbccdd)
			packet := switchPacket{frame: ethernetFrame(), metadata: &meta, registerB: 0x12345678, flowTag: 0xabcdef}
			// Real terminal wire action proves downstream C5 matching; the typed
			// evaluation check also verifies unrelated runtime metadata survives.
			if _, err := m.forwardSwitch(packet); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 1 {
				t.Fatalf("hashresult C5 wanted%08x", want)
			}
			hit, match, evaluation, lookupErr := m.evaluateFlowTagged(table, switchMatch(packet), packet.frame, time.Now(), packet.registerB, packet.flowTag)
			if lookupErr != nil {
				t.Fatal(lookupErr)
			}
			if hit == nil || binary.BigEndian.Uint32(match[216:]) != want || binary.BigEndian.Uint32(match[232:]) != 0xfedcba98 || binary.BigEndian.Uint32(match[236:]) != 0xaabbccdd || evaluation.registerB != packet.registerB || evaluation.flowTag != packet.flowTag || !bytes.Equal(evaluation.frame, packet.frame) {
				t.Fatal("hash copy clobbered unrelated state")
			}
			if hit, err := m.lookupFlow(table, switchMatch(packet)); err == nil || hit != nil {
				t.Fatal("read-only executed hash copy")
			}
			ownerStatus(t, m, 0xa01, st, 16, 6)
			delIndex := uint16(2)
			if second != 0 {
				delIndex = 4
			}
			postGTA(t, m, mem, sq, offsetWQE(sq, rtc, delIndex, 0, true))
			if _, err := m.forwardSwitch(packet); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 1 {
				t.Fatal("deleted hash copy forwarded")
			}
		})
	}
}
func TestHWSHashResultFullStrictForms(t *testing.T) {
	valid := []byte{0x30, 0x81, 0, 0, 0, 0x56, 0, 0}
	if _, ok := parseMetadataAction(valid); ok {
		t.Fatal("firmware metadata accepted hash source")
	}
	for _, change := range []struct {
		at    int
		value byte
	}{{0, 0x10}, {2, 1}, {3, 7}, {5, 0x53}, {6, 5}, {7, 1}} {
		a := bytes.Clone(valid)
		a[change.at] = change.value
		if _, ok := parseHWSMetadataAction(a); ok {
			t.Fatalf("unsupported hash form %x", a)
		}
	}
	m, mem, _, sq, rtc, _ := offsetFixture(t)
	leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	stc := binary.BigEndian.Uint32(leaf.context[32:])
	st := stcModify(0, stc, 5, 5, 6, 0)
	copy(st[48:], valid)
	mustCommand(t, m, 0xa01, st)
	for _, at := range []int{88, 92, -1} {
		resetGTAQueue(t, m, sq)
		w := offsetWQE(sq, rtc, 0, 0, false)
		binary.BigEndian.PutUint32(w[20:], 3<<29)
		binary.BigEndian.PutUint32(w[32:], 5)
		clear(w[36:40])
		if at >= 0 {
			binary.BigEndian.PutUint32(w[at:], 1)
		} else {
			leaf.context[16] &^= 0xc0 // A normal hash-update RTC is outside this slice.
			leaf.context[21] = 0
			if err := m.validateRTC(leaf.owner, leaf.context[:]); err != nil {
				t.Fatalf("normal RTC fixture is invalid: %v", err)
			}
		}
		postGTA(t, m, mem, sq, w)
		if mem.data[0x40000+((m.cqs[1].producer-1)%4)*64+63]>>4 != 0xd || len(leaf.indexed) != 0 {
			t.Fatalf("runtime operand at%d accepted", at)
		}
	}
}
