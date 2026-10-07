// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

func rtcRequest(t *testing.T, m *Model, uid uint16, direction byte) []byte {
	t.Helper()
	pd := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
	def := hwsRequest(uid, 0x18, 0, 144)
	def[35] = 61
	defID := mustCommand(t, m, 0xa00, def)
	ste := hwsRequest(uid, 0x42, 0, 144)
	ste[12], ste[33] = 2, direction
	steID := mustCommand(t, m, 0xa00, ste)
	stc := hwsRequest(uid, 0x40, 0, 144)
	stc[33] = direction
	stcID := mustCommand(t, m, 0xa00, stc)
	in := hwsRequest(uid, 0x41, 0, 144)
	binary.BigEndian.PutUint32(in[32:], pd)
	in[39], in[40], in[41] = 2, 4, direction
	binary.BigEndian.PutUint32(in[44:], defID)
	binary.BigEndian.PutUint32(in[48:], stcID)
	binary.BigEndian.PutUint32(in[52:], steID)
	return in
}
func rtcBind(uid uint16, table, rx, tx uint32) []byte {
	in := steeringRequest(uid, 64)
	in[15], in[16] = 2, 4
	binary.BigEndian.PutUint32(in[20:], table)
	binary.BigEndian.PutUint32(in[48:], rx)
	binary.BigEndian.PutUint32(in[52:], tx)
	return in
}
func TestHWSRTCGraphAndBinding(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	rxin := rtcRequest(t, m, uid, 0xa)
	rx := mustCommand(t, m, 0xa00, rxin)
	tx := mustCommand(t, m, 0xa00, rtcRequest(t, m, uid, 0xb))
	table := steeringRequest(uid, 64)
	table[16], table[26] = 4, 0x80
	tid := mustCommand(t, m, 0x930, table)
	mustCommand(t, m, 0x93c, rtcBind(uid, tid, rx, tx))
	assertDestroyReference(t, m, 0xa03, hwsRequest(uid, 0x41, rx, 16))
	for _, ref := range []struct {
		kind uint16
		at   int
	}{{0x18, 44}, {0x40, 48}, {0x42, 52}} {
		assertDestroyReference(t, m, 0xa03, hwsRequest(uid, ref.kind, binary.BigEndian.Uint32(rxin[ref.at:]), 16))
	}
	pd := steeringRequest(uid, 16)
	copy(pd[8:12], rxin[32:36])
	ownerStatus(t, m, 0x801, pd, 16, 6)
	// Userspace cannot acquire root authority or mix firmware entries into RTC tables.
	root := steeringRequest(uid, 64)
	root[16] = 4
	binary.BigEndian.PutUint32(root[20:], tid)
	ownerStatus(t, m, 0x92f, root, 16, 2)
	group := steeringRequest(uid, 1024)
	group[16] = 4
	binary.BigEndian.PutUint32(group[20:], tid)
	ownerStatus(t, m, 0x933, group, 16, 2)
	if _, _, end, lookupErr := m.walkFlowResult(tid, [512]byte{}, nil); lookupErr != nil || end != flowMiss {
		t.Fatal("empty RTC should miss without firmware execution")
	}
	mustCommand(t, m, 0x93c, rtcBind(uid, tid, 0, 0))
	ownerStatus(t, m, 0xa03, hwsRequest(uid, 0x41, rx, 16), 16, 0)
	for _, ref := range []struct {
		kind uint16
		at   int
	}{{0x18, 44}, {0x40, 48}, {0x42, 52}} {
		ownerStatus(t, m, 0xa03, hwsRequest(uid, ref.kind, binary.BigEndian.Uint32(rxin[ref.at:]), 16), 16, 0)
	}
	ownerStatus(t, m, 0x801, pd, 16, 0)
}

func TestHWSRTCValidationAndAtomicBinding(t *testing.T) {
	m, _ := sfManager(t)
	uid, other := steeringUID(t, m), steeringUID(t, m)
	valid := rtcRequest(t, m, uid, 0xa)
	for _, at := range []int{4, 12, 16, 23, 24, 31, 32, 36, 37, 38, 42, 43, 60, 64, 143} {
		bad := append([]byte(nil), valid...)
		bad[at] = 0x80
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	for _, at := range []int{32, 44, 48, 52} {
		bad := append([]byte(nil), valid...)
		binary.BigEndian.PutUint32(bad[at:], 0xffffff)
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	bad := append([]byte(nil), valid...)
	binary.BigEndian.PutUint16(bad[2:], other)
	ownerStatus(t, m, 0xa00, bad, 16, 3)
	bad = append([]byte(nil), valid...)
	bad[41] = 0xb
	ownerStatus(t, m, 0xa00, bad, 16, 3)
	for _, offset := range []uint32{1, 4, 0xffffffff} {
		bad = append([]byte(nil), valid...)
		binary.BigEndian.PutUint32(bad[56:], offset)
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	// A smaller aligned slice fits inside the STE range.
	slice := append([]byte(nil), valid...)
	slice[39] = 1
	binary.BigEndian.PutUint32(slice[56:], 2)
	sliced := mustCommand(t, m, 0xa00, slice)
	rx := mustCommand(t, m, 0xa00, valid)
	tx := mustCommand(t, m, 0xa00, rtcRequest(t, m, uid, 0xb))
	foreign := mustCommand(t, m, 0xa00, rtcRequest(t, m, other, 0xa))
	table := steeringRequest(uid, 64)
	table[16], table[26] = 4, 0x80
	tid := mustCommand(t, m, 0x930, table)
	mustCommand(t, m, 0x93c, rtcBind(uid, tid, rx, tx))
	for _, refs := range [][2]uint32{{tx, rx}, {foreign, tx}, {rx, 0xffffff}} {
		ownerStatus(t, m, 0x93c, rtcBind(uid, tid, refs[0], refs[1]), 16, 3)
	}
	for _, at := range []int{4, 8, 14, 24, 25, 26, 27, 32, 47, 56, 63} {
		malformed := rtcBind(uid, tid, 0, 0)
		malformed[at] = 1
		ownerStatus(t, m, 0x93c, malformed, 16, 3)
	}
	combined := rtcBind(uid, tid, 0, 0)
	combined[15] = 4
	ownerStatus(t, m, 0x93c, combined, 16, 3)
	ownerStatus(t, m, 0x93c, rtcBind(other, tid, 0, 0), 16, 3)
	if m.tables[tid].rtcs != [2]uint32{rx, tx} {
		t.Fatal("failed bind changed live references")
	}
	// A CREATE must not become an UPDATE by supplying an existing table ID.
	ownerStatus(t, m, 0x930, rtcBind(uid, tid, 0, 0), 16, 3)
	mustCommand(t, m, 0x93c, rtcBind(uid, tid, sliced, tx))
	ownerStatus(t, m, 0xa03, hwsRequest(uid, 0x41, rx, 16), 16, 0)
	destroy := steeringRequest(uid, 64)
	destroy[16] = 4
	binary.BigEndian.PutUint32(destroy[20:], tid)
	ownerStatus(t, m, 0x931, destroy, 16, 0)
	ownerStatus(t, m, 0xa03, hwsRequest(uid, 0x41, sliced, 16), 16, 0)
	ownerStatus(t, m, 0xa03, hwsRequest(uid, 0x41, sliced, 16), 16, 5)
}

func TestHWSRTCMissAndKernelTable(t *testing.T) {
	m, _ := sfManager(t)
	table := make([]byte, 64)
	table[16] = 4
	miss := mustCommand(t, m, 0x930, table)
	in := rtcRequest(t, m, 0, 0xa)
	binary.BigEndian.PutUint32(in[60:], miss)
	rtc := mustCommand(t, m, 0xa00, in)
	destroy := make([]byte, 64)
	destroy[16] = 4
	binary.BigEndian.PutUint32(destroy[20:], miss)
	assertDestroyReference(t, m, 0x931, destroy)
	table[26] = 0x80
	binary.BigEndian.PutUint32(table[48:], rtc)
	id := mustCommand(t, m, 0x930, table)
	root := make([]byte, 64)
	root[16] = 4
	binary.BigEndian.PutUint32(root[20:], id)
	ownerStatus(t, m, 0x92f, root, 16, 0)
	// Firmware table misses cannot smuggle an RTC table into execution.
	bad := make([]byte, 64)
	bad[16], bad[24] = 4, 1
	binary.BigEndian.PutUint32(bad[28:], id)
	ownerStatus(t, m, 0x930, bad, 16, 5)
	ownerStatus(t, m, 0x103, make([]byte, 16), 16, 6)
	m.resetResources()
	if len(m.tables) != 0 || len(m.hwsLeaves) != 0 {
		t.Fatal("reset retained RTC graph")
	}
}

func TestHWSRTCReferenceOwnershipAndCapacity(t *testing.T) {
	m, _ := sfManager(t)
	uid, other := steeringUID(t, m), steeringUID(t, m)
	own := rtcRequest(t, m, uid, 0xa)
	foreign := rtcRequest(t, m, other, 0xa)
	for _, at := range []int{32, 44, 48, 52} {
		mixed := append([]byte(nil), own...)
		copy(mixed[at:at+4], foreign[at:at+4])
		ownerStatus(t, m, 0xa00, mixed, 16, 3)
	}
	for _, spec := range []struct {
		owner uint16
		kind  byte
	}{{other, 4}, {uid, 0}} {
		table := steeringRequest(spec.owner, 64)
		table[16] = spec.kind
		id := mustCommand(t, m, 0x930, table)
		mixed := append([]byte(nil), own...)
		binary.BigEndian.PutUint32(mixed[60:], id)
		ownerStatus(t, m, 0xa00, mixed, 16, 3)
	}
	for range 256 {
		mustCommand(t, m, 0xa00, own)
	}
	ownerStatus(t, m, 0xa00, own, 16, 0xf)
	q := hwsRequest(uid, 0x41, 1, 16)
	out := ownerStatus(t, m, 0xa02, q, 144, 0)
	for i := 16; i < 144; i++ {
		if out[i] != own[i] {
			t.Fatal("RTC descriptor round trip changed")
		}
	}
	ownerStatus(t, m, 0xa02, hwsRequest(other, 0x41, 1, 16), 144, 3)
	ownerStatus(t, m, 0xa03, hwsRequest(other, 0x41, 1, 16), 16, 3)
	binary.BigEndian.PutUint32(q[12:], 1)
	ownerStatus(t, m, 0xa02, q, 144, 3)
	modify := append([]byte(nil), own...)
	binary.BigEndian.PutUint32(modify[8:], 1)
	ownerStatus(t, m, 0xa01, modify, 16, 2)
	ownerStatus(t, m, 0xa03, hwsRequest(uid, 0x41, 100, 16), 16, 0)
	if got := mustCommand(t, m, 0xa00, own); got != 100 {
		t.Fatalf("RTC reused id%d", got)
	}
	destroy := make([]byte, 16)
	binary.BigEndian.PutUint16(destroy[10:], uid)
	ownerStatus(t, m, 0xa06, destroy, 16, 6)
}
