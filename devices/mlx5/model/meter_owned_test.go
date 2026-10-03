// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func ownedMeterRequest(uid uint16, pd uint32, log byte) []byte {
	in := hwsRequest(uid, meterObjectType, 0, 144)
	in[12] = log
	binary.BigEndian.PutUint32(in[32:], pd)
	return in
}
func TestOwnedMeterBudgetAndProtection(t *testing.T) {
	m, _ := sfManager(t)
	uid, other := steeringUID(t, m), steeringUID(t, m)
	pd := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
	id := mustCommand(t, m, 0xa00, ownedMeterRequest(uid, pd, 13))
	if len(m.meters) != 8192 || id%8192 != 0 {
		t.Fatal("meter budget")
	}
	ownerStatus(t, m, 0xa00, ownedMeterRequest(uid, pd, 0), 16, 0xf)
	ownerStatus(t, m, 0xa00, ownedMeterRequest(uid, pd, 14), 16, 3)
	ownerStatus(t, m, 0xa00, ownedMeterRequest(other, pd, 0), 16, 3)
	q := hwsRequest(uid, meterObjectType, id, 16)
	binary.BigEndian.PutUint32(q[12:], 8191)
	out := ownerStatus(t, m, 0xa02, q, 144, 0)
	if binary.BigEndian.Uint32(out[32:]) != pd {
		t.Fatal("meter PD query")
	}
	q = hwsRequest(other, meterObjectType, id, 16)
	ownerStatus(t, m, 0xa02, q, 144, 3)
	ownerStatus(t, m, 0xa03, q, 16, 3)
	d := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(d[8:], pd)
	ownerStatus(t, m, 0x801, d, 16, 6)
	ctxFree := make([]byte, 16)
	binary.BigEndian.PutUint16(ctxFree[10:], uid)
	ownerStatus(t, m, 0xa06, ctxFree, 16, 6)
	ownerStatus(t, m, 0xa03, hwsRequest(uid, meterObjectType, id+1, 16), 16, 5)
	mustCommand(t, m, 0xa03, hwsRequest(uid, meterObjectType, id, 16))
	if got := mustCommand(t, m, 0xa00, ownedMeterRequest(uid, pd, 13)); got != id {
		t.Fatal("range reuse")
	}
	m.resetResources()
	if len(m.meters) != 0 {
		t.Fatal("reset meter leak")
	}
}
func TestOwnedMeterKernelIsolationAndReferences(t *testing.T) {
	m, _, _ := packetFixture(t)
	uid := steeringUID(t, m)
	pd := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
	id := mustCommand(t, m, 0xa00, ownedMeterRequest(uid, pd, 0))
	// Even a kernel queue with the same numeric PD cannot write a user object.
	sq := m.objects[resourceKey{0x904, 1}]
	oldPD := get32(sq.context[48:], "wq", "pd")
	set(sq.context[48:], "wq", "pd", uint64(pd))
	if m.writeMeterASO(sq, meterWQE(id)) || !allZero(m.meters[id].data[:]) {
		t.Fatal("kernel queue wrote owned meter")
	}
	set(sq.context[48:], "wq", "pd", uint64(oldPD))
	ctx := make([]byte, 1024)
	binary.BigEndian.PutUint32(ctx[576:], 0x80000000|id)
	binary.BigEndian.PutUint32(ctx[580:], 0x02000004)
	if _, valid := m.parseMeterAction(ctx); valid {
		t.Fatal("kernel flow accepted user meter")
	}
	m.tables[123] = &flowTable{entries: map[uint32]*flowEntry{0: {meter: &meterAction{id: id}}}}
	ownerStatus(t, m, 0xa03, hwsRequest(uid, meterObjectType, id, 16), 16, 6)
	delete(m.tables, 123)
	mustCommand(t, m, 0xa03, hwsRequest(uid, meterObjectType, id, 16))
	d := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(d[8:], pd)
	mustCommand(t, m, 0x801, d)
	free := make([]byte, 16)
	binary.BigEndian.PutUint16(free[10:], uid)
	mustCommand(t, m, 0xa06, free)
	ownerStatus(t, m, 0xa00, ownedMeterRequest(uid, pd, 0), 16, 3)
}
