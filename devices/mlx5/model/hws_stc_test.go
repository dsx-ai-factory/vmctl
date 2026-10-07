// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

func stcModify(uid uint16, id, offset uint32, action, position byte, target uint32) []byte {
	in := hwsRequest(uid, 0x40, id, 144)
	binary.BigEndian.PutUint32(in[12:], offset)
	in[23], in[34], in[35] = 1, position, action
	binary.BigEndian.PutUint32(in[48:], target)
	return in
}

func TestHWSSTCActions(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := hwsRequest(uid, 0x40, 0, 144)
	in[12], in[33] = 2, 0xa
	id := mustCommand(t, m, 0xa00, in)
	table := steeringRequest(uid, 64)
	table[16] = 4
	tid := mustCommand(t, m, 0x930, table)
	counter := mustCommand(t, m, 0x939, steeringRequest(uid, 16))
	for i, a := range []struct {
		action, position byte
		target           uint32
	}{{0x83, 3, 0}, {0, 5, 0}, {0x82, 3, tid}, {0x14, 0, counter}} {
		mustCommand(t, m, 0xa01, stcModify(uid, id, uint32(i), a.action, a.position, a.target))
		q := hwsRequest(uid, 0x40, id, 16)
		binary.BigEndian.PutUint32(q[12:], uint32(i))
		out := ownerStatus(t, m, 0xa02, q, 144, 0)
		if out[33] != 0xa || out[34] != a.position || out[35] != a.action || binary.BigEndian.Uint32(out[48:52]) != a.target || !allZero(out[16:24]) {
			t.Fatalf("invalid action query %x", out[16:52])
		}
	}
	destroy := steeringRequest(uid, 64)
	destroy[16] = 4
	binary.BigEndian.PutUint32(destroy[20:], tid)
	assertDestroyReference(t, m, 0x931, destroy)
	dc := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(dc[8:], counter)
	ownerStatus(t, m, 0x93a, dc, 16, 6)
	mustCommand(t, m, 0xa01, stcModify(uid, id, 2, 0x83, 3, 0))
	ownerStatus(t, m, 0x931, destroy, 16, 0)
	ownerStatus(t, m, 0xa03, hwsRequest(uid, 0x40, id, 16), 16, 0)
	ownerStatus(t, m, 0x93a, dc, 16, 0)
}

func TestHWSSTCValidationAndOwnership(t *testing.T) {
	m, _ := sfManager(t)
	uid, other := steeringUID(t, m), steeringUID(t, m)
	in := hwsRequest(uid, 0x40, 0, 144)
	in[12], in[33] = 2, 0xb
	id := mustCommand(t, m, 0xa00, in)
	valid := stcModify(uid, id, 1, 0x83, 3, 0)
	mustCommand(t, m, 0xa01, valid)
	q := hwsRequest(uid, 0x40, id, 16)
	binary.BigEndian.PutUint32(q[12:], 1)
	for _, at := range []int{4, 5, 16, 22, 24, 31, 32, 33, 36, 47, 48, 63, 64, 143} {
		bad := append([]byte(nil), valid...)
		bad[at] = 1
		ownerStatus(t, m, 0xa01, bad, 16, 3)
	}
	for _, selector := range []uint64{0, 2, 3, 1 << 63} {
		bad := append([]byte(nil), valid...)
		binary.BigEndian.PutUint64(bad[16:], selector)
		ownerStatus(t, m, 0xa01, bad, 16, 3)
	}
	for _, offset := range []uint32{4, 0x80000000, 0xffffffff} {
		ownerStatus(t, m, 0xa01, stcModify(uid, id, offset, 0x83, 3, 0), 16, 3)
	}
	for _, action := range []byte{0x10, 0xff} {
		ownerStatus(t, m, 0xa01, stcModify(uid, id, 1, action, 3, 0), 16, 2)
	}
	ownerStatus(t, m, 0xa01, stcModify(uid, id, 1, 0x81, 3, 0), 16, 3) // NIC TIR is invalid in the FDB.
	ownerStatus(t, m, 0xa01, stcModify(uid, id, 1, 0x80, 3, 0), 16, 3) // Indexed jump needs an allocated STE pool.
	ownerStatus(t, m, 0xa01, stcModify(uid, id, 1, 6, 3, 0), 16, 3)    // Recognized SET, malformed position/field.
	ownerStatus(t, m, 0xa01, stcModify(uid, id, 1, 0x83, 5, 0), 16, 3)
	ownerStatus(t, m, 0xa01, stcModify(uid, id+1, 0, 0x83, 3, 0), 16, 3)
	ownerStatus(t, m, 0xa01, stcModify(other, id, 1, 0x83, 3, 0), 16, 3)
	ownerStatus(t, m, 0xa01, stcModify(0, id, 1, 0x83, 3, 0), 16, 3)
	ownerStatus(t, m, 0xa01, valid[:64], 16, 3)
	out := ownerStatus(t, m, 0xa02, q, 144, 0)
	if out[35] != 0x83 || out[33] != 0xb {
		t.Fatal("invalid update changed descriptor")
	}
	clear(q[12:])
	out = ownerStatus(t, m, 0xa02, q, 144, 0)
	if out[35] != 0 {
		t.Fatal("neighbor slot changed")
	}
	// Default NOP slots used by OFED action.c, with strict zero parameters.
	for _, pos := range []byte{0, 5, 6, 7} {
		mustCommand(t, m, 0xa01, stcModify(uid, id, 0, 0, pos, 0))
	}
	ownerStatus(t, m, 0xa01, stcModify(uid, id, 0, 0, 3, 0), 16, 3)
	// Foreign FDB and own NIC tables cannot satisfy an FDB table reference.
	for _, spec := range []struct {
		owner uint16
		kind  byte
	}{{other, 4}, {uid, 0}} {
		table := steeringRequest(spec.owner, 64)
		table[16] = spec.kind
		tid := mustCommand(t, m, 0x930, table)
		ownerStatus(t, m, 0xa01, stcModify(uid, id, 1, 0x82, 3, tid), 16, 3)
	}
	foreignCounter := mustCommand(t, m, 0x939, steeringRequest(other, 16))
	ownerStatus(t, m, 0xa01, stcModify(uid, id, 1, 0x14, 0, foreignCounter), 16, 3)
	ownerStatus(t, m, 0xa01, stcModify(uid, id, 1, 0x14, 0, 0xffffff), 16, 3)
	ownerStatus(t, m, 0xa01, stcModify(uid, id, 1, 0x82, 3, 0xffffff), 16, 3)
	ownerStatus(t, m, 0xa03, hwsRequest(other, 0x40, id, 16), 16, 3)
	ownerStatus(t, m, 0xa03, hwsRequest(uid, 0x40, id, 16), 16, 0)
	ownerStatus(t, m, 0xa01, valid, 16, 5)
}

func TestHWSSTCRangeLifecycle(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := hwsRequest(uid, 0x40, 0, 144)
	in[33] = 0xa
	for _, at := range []int{16, 23, 32, 34, 35, 48, 143} {
		bad := append([]byte(nil), in...)
		bad[at] = 1
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	for range 128 {
		mustCommand(t, m, 0xa00, in)
	}
	remaining := hwsSTCLimit - 128
	for log := 10; log >= 0; log-- {
		in[12] = byte(log)
		for remaining >= 1<<log {
			mustCommand(t, m, 0xa00, in)
			remaining -= 1 << log
		}
	}
	in[12] = 0
	ownerStatus(t, m, 0xa00, in, 16, 0xf)
	ownerStatus(t, m, 0xa03, hwsRequest(uid, 0x40, 100, 16), 16, 0)
	if got := mustCommand(t, m, 0xa00, in); got != 100 {
		t.Fatalf("reallocated %d", got)
	}
	destroy := make([]byte, 16)
	binary.BigEndian.PutUint16(destroy[10:], uid)
	ownerStatus(t, m, 0xa06, destroy, 16, 6)
	ownerStatus(t, m, 0x103, make([]byte, 16), 16, 6)
	m.resetResources()
	if len(m.hwsLeaves) != 0 {
		t.Fatal("reset leaked STCs")
	}
}

func TestHWSSTCFailedReplacementKeepsBulkCounterReference(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := hwsRequest(uid, 0x40, 0, 144)
	in[33] = 0xa
	id := mustCommand(t, m, 0xa00, in)
	alloc := steeringRequest(uid, 16)
	alloc[15] = 1
	base := mustCommand(t, m, 0x939, alloc)
	mustCommand(t, m, 0xa01, stcModify(uid, id, 0, 0x14, 0, base+3))
	ownerStatus(t, m, 0xa01, stcModify(uid, id, 0, 0x82, 3, 0xffffff), 16, 3)
	free := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(free[8:], base)
	ownerStatus(t, m, 0x93a, free, 16, 6)
	mustCommand(t, m, 0xa01, stcModify(uid, id, 0, 0x83, 3, 0))
	ownerStatus(t, m, 0x93a, free, 16, 0)
}
