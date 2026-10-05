// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

func missModify(uid uint16, id uint32, selector byte, target, rx, tx uint32) []byte {
	in := rtcBind(uid, id, rx, tx)
	in[15] = selector
	if target != 0 {
		in[24] = 1
		binary.BigEndian.PutUint32(in[28:], target)
	}
	return in
}
func graphTable(t *testing.T, m *Model, uid uint16, level byte, rtc bool) uint32 {
	t.Helper()
	in := steeringRequest(uid, 64)
	in[16], in[25] = 4, level
	if rtc {
		in[26] = 0x80
	}
	return mustCommand(t, m, 0x930, in)
}
func TestHWSRTCMissSelectors(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	table := graphTable(t, m, uid, 0, true)
	target := graphTable(t, m, uid, 1, false)
	rx := mustCommand(t, m, 0xa00, rtcRequest(t, m, uid, 0xa))
	mustCommand(t, m, 0x93c, rtcBind(uid, table, rx, 0))
	mustCommand(t, m, 0x93c, missModify(uid, table, 1, target, 0, 0))
	if m.tables[table].rtcs[0] != rx {
		t.Fatal("GOTO miss reset RTC")
	}
	destroy := steeringRequest(uid, 64)
	destroy[16] = 4
	binary.BigEndian.PutUint32(destroy[20:], target)
	assertDestroyReference(t, m, 0x931, destroy)
	// RTC-only update preserves the miss target.
	mustCommand(t, m, 0x93c, rtcBind(uid, table, 0, 0))
	assertDestroyReference(t, m, 0x931, destroy)
	mustCommand(t, m, 0x93c, missModify(uid, table, 3, target, rx, 0))
	// DEFAULT preserves RTC; unbinding requires the RTC selector.
	mustCommand(t, m, 0x93c, missModify(uid, table, 1, 0, 0, 0))
	if m.tables[table].rtcs != [2]uint32{rx, 0} {
		t.Fatal("DEFAULT disconnected RTC")
	}
	ownerStatus(t, m, 0x931, destroy, 16, 0)
	assertDestroyReference(t, m, 0xa03, hwsRequest(uid, 0x41, rx, 16))
	mustCommand(t, m, 0x93c, rtcBind(uid, table, 0, 0))
	ownerStatus(t, m, 0xa03, hwsRequest(uid, 0x41, rx, 16), 16, 0)
}

func TestHWSRTCMissAtomicReplacementAndIsolation(t *testing.T) {
	m, _ := sfManager(t)
	uid, other := steeringUID(t, m), steeringUID(t, m)
	table := graphTable(t, m, uid, 2, true)
	first := graphTable(t, m, uid, 3, false)
	second := graphTable(t, m, uid, 4, true)
	rx := mustCommand(t, m, 0xa00, rtcRequest(t, m, uid, 0xa))
	tx := mustCommand(t, m, 0xa00, rtcRequest(t, m, uid, 0xb))
	foreignRTC := mustCommand(t, m, 0xa00, rtcRequest(t, m, other, 0xa))
	mustCommand(t, m, 0x93c, missModify(uid, table, 3, first, rx, tx))
	foreign := graphTable(t, m, other, 5, false)
	nic := steeringRequest(uid, 64)
	nic[25] = 5
	nicID := mustCommand(t, m, 0x930, nic)
	for _, target := range []uint32{foreign, table, nicID, 0xffffff} {
		ownerStatus(t, m, 0x93c, missModify(uid, table, 3, target, 0, 0), 16, 3)
	}
	for _, refs := range [][2]uint32{{foreignRTC, tx}, {tx, rx}, {rx, 0xffffff}} {
		ownerStatus(t, m, 0x93c, missModify(uid, table, 3, second, refs[0], refs[1]), 16, 3)
	}
	ownerStatus(t, m, 0x93c, missModify(other, table, 1, second, 0, 0), 16, 3)
	badDefault := missModify(uid, table, 3, 0, rx, tx)
	binary.BigEndian.PutUint32(badDefault[28:], first)
	ownerStatus(t, m, 0x93c, badDefault, 16, 3)
	if m.tables[table].rtcs != [2]uint32{rx, tx} || get(m.tables[table].context, "flow_table_context", "table_miss_id") != uint64(first) {
		t.Fatal("failed replacement changed graph")
	}
	destroy := steeringRequest(uid, 64)
	destroy[16] = 4
	binary.BigEndian.PutUint32(destroy[20:], first)
	assertDestroyReference(t, m, 0x931, destroy)
	// An RTC-only failure must also leave the miss reference intact.
	ownerStatus(t, m, 0x93c, rtcBind(uid, table, foreignRTC, tx), 16, 3)
	assertDestroyReference(t, m, 0x931, destroy)
	mustCommand(t, m, 0x93c, missModify(uid, table, 3, second, 0, 0))
	ownerStatus(t, m, 0x931, destroy, 16, 0)
	ownerStatus(t, m, 0x93c, missModify(uid, table, 1, first, 0, 0), 16, 3)
	ownerStatus(t, m, 0xa03, hwsRequest(uid, 0x41, rx, 16), 16, 0)
	// Graph validation prevents a reverse miss edge even without level ordering.
	ownerStatus(t, m, 0x93c, missModify(uid, second, 1, table, 0, 0), 16, 3)
	binary.BigEndian.PutUint32(destroy[20:], second)
	assertDestroyReference(t, m, 0x931, destroy)
	mustCommand(t, m, 0x93c, missModify(uid, table, 3, 0, 0, 0))
	ownerStatus(t, m, 0x931, destroy, 16, 0)
}

func TestHWSRTCMissMalformedSelectors(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	table := graphTable(t, m, uid, 0, true)
	target := graphTable(t, m, uid, 1, false)
	for _, selector := range []byte{0, 4, 7, 0xff} {
		ownerStatus(t, m, 0x93c, missModify(uid, table, selector, target, 0, 0), 16, 3)
	}
	valid := missModify(uid, table, 1, target, 0, 0)
	for _, at := range []int{4, 8, 14, 25, 26, 27, 28, 32, 47, 48, 55, 56, 63} {
		in := append([]byte(nil), valid...)
		in[at] = 1
		ownerStatus(t, m, 0x93c, in, 16, 3)
	}
	invalid := append([]byte(nil), valid...)
	invalid[24] = 2
	ownerStatus(t, m, 0x93c, invalid, 16, 3)
	invalid = append([]byte(nil), valid...)
	invalid[24] = 0
	ownerStatus(t, m, 0x93c, invalid, 16, 3)
	ownerStatus(t, m, 0x93c, missModify(uid, table, 2, target, 0, 0), 16, 3)
	mustCommand(t, m, 0x93c, valid)
	if _, _, end, lookupErr := m.walkFlowResult(table, [512]byte{}, nil); lookupErr != nil || end != flowMiss {
		t.Fatal("unbound RTC did not follow its empty fallback table")
	}
	m.resetResources()
	if len(m.tables) != 0 || len(m.hwsLeaves) != 0 {
		t.Fatal("reset leaked graph")
	}
}
