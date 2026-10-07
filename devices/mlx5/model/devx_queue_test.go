// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

func queueUMEM(t *testing.T, m *Model, uid uint16, page uint64) uint32 {
	t.Helper()
	in := steeringRequest(uid, 56)
	binary.BigEndian.PutUint64(in[40:], 1)
	binary.BigEndian.PutUint64(in[48:], page)
	return mustCommand(t, m, 0xa08, in)
}
func devxQueueFixture(t *testing.T) (*Model, *memory, uint16, uint32, uint32, uint32, []byte) {
	t.Helper()
	m, mem := sfManager(t)
	eq := createTestEQ(t, m)
	uid := steeringUID(t, m)
	uar := mustCommand(t, m, 0x802, steeringRequest(uid, 16))
	pd := mustCommand(t, m, 0x800, steeringRequest(uid, 16))
	cq := steeringRequest(uid, 280)
	for k, v := range map[string]uint64{"log_cq_size": 2, "uar_page": uint64(uar), "c_eqn_or_apu_element": uint64(eq), "dbr_addr": 0x30000} {
		set(cq[16:80], "cqc", k, v)
	}
	binary.BigEndian.PutUint64(cq[272:], 0x40000)
	cqn := mustCommand(t, m, 0x400, cq)
	ring := queueUMEM(t, m, uid, 0x50001)
	db := queueUMEM(t, m, uid, 0x31001)
	in := steeringRequest(uid, 272)
	in[32], in[33] = 0x10, 1
	set(in[32:], "sqc", "cqn", uint64(cqn))
	wq := in[80:]
	for k, v := range map[string]uint64{"pd": uint64(pd), "uar_page": uint64(uar), "wq_type": 1, "log_wq_stride": 6, "log_wq_sz": 2} {
		set(wq, "wq", k, v)
	}
	wq[36] = 0xc0
	binary.BigEndian.PutUint32(wq[40:], db)
	binary.BigEndian.PutUint32(wq[44:], ring)
	sqn := mustCommand(t, m, 0x904, in)
	state := steeringRequest(uid, 272)
	binary.BigEndian.PutUint32(state[8:], sqn)
	set(state[32:], "sqc", "state", 1)
	mustCommand(t, m, 0x905, state)
	return m, mem, uid, uar, cqn, sqn, in
}
func ringOwnedSQ(t *testing.T, m *Model, uar, sqn uint32) {
	t.Helper()
	var db [8]byte
	binary.BigEndian.PutUint32(db[4:], sqn<<8|1)
	if err := m.Write(uint64(uar)<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
}
func TestDevXNonWireQueueNOPAndErrorRecovery(t *testing.T) {
	m, mem, uid, uar, cqn, sqn, _ := devxQueueFixture(t)
	post := func(op byte) {
		clear(mem.data[0x50000:0x50040])
		mem.data[0x50003] = op
		binary.BigEndian.PutUint32(mem.data[0x50004:], sqn<<8|1)
		mem.data[0x5000b] = 8
		binary.BigEndian.PutUint32(mem.data[0x31004:], 1)
		ringOwnedSQ(t, m, uar, sqn)
	}
	post(0)
	if m.cqs[cqn].producer != 1 || mem.data[0x4003f] != 0 {
		t.Fatal("NOP did not produce real CQE")
	}
	state := steeringRequest(uid, 272)
	state[8] = 0x10
	state[11] = byte(sqn)
	mustCommand(t, m, 0x905, state)
	state[8] = 0
	set(state[32:], "sqc", "state", 1)
	mustCommand(t, m, 0x905, state)
	post(0x2c)
	if mem.data[0x4007f] != 0xd0 || get(m.objects[resourceKey{0x904, sqn}].context, "sqc", "state") != 3 {
		t.Fatal("unsupported steering WQE did not error")
	}
	state[8] = 0x30
	set(state[32:], "sqc", "state", 0)
	mustCommand(t, m, 0x905, state)
	state[8] = 0
	set(state[32:], "sqc", "state", 1)
	mustCommand(t, m, 0x905, state)
	post(0)
	if m.cqs[cqn].producer != 3 || mem.data[0x400bf] != 0 {
		t.Fatal("queue failed to recover")
	}
}

func TestDevXQueueOwnershipBoundsAndLifetime(t *testing.T) {
	m, _, uid, _, cqn, sqn, valid := devxQueueFixture(t)
	other := steeringUID(t, m)
	for _, op := range []uint16{0x401, 0x402, 0x906, 0x907} {
		in := steeringRequest(other, 16)
		id := sqn
		size := 16
		if op < 0x900 {
			id = cqn
		}
		if op == 0x402 || op == 0x907 {
			size = 272
		}
		binary.BigEndian.PutUint32(in[8:], id)
		ownerStatus(t, m, op, in, size, 5)
	}
	before := len(m.objects)
	for _, at := range []int{8, 16, 32, 33, 34, 36, 44, 64, 80, 81, 84, 88, 92, 112, 114, 116, 119, 136, 271} {
		bad := append([]byte(nil), valid...)
		bad[at] ^= 0x80
		ownerStatus(t, m, 0x904, bad, 16, 3)
	}
	foreignPD := mustCommand(t, m, 0x800, steeringRequest(other, 16))
	foreignUAR := mustCommand(t, m, 0x802, steeringRequest(other, 16))
	for _, ref := range []struct {
		name string
		id   uint32
	}{{"pd", foreignPD}, {"uar_page", foreignUAR}} {
		bad := append([]byte(nil), valid...)
		set(bad[80:], "wq", ref.name, uint64(ref.id))
		ownerStatus(t, m, 0x904, bad, 16, 3)
	}
	foreignMemory := queueUMEM(t, m, other, 0x60001)
	for _, at := range []int{120, 124} {
		bad := append([]byte(nil), valid...)
		binary.BigEndian.PutUint32(bad[at:], foreignMemory)
		ownerStatus(t, m, 0x904, bad, 16, 3)
	}
	for _, offset := range []uint64{8, 4096, ^uint64(0)} {
		bad := append([]byte(nil), valid...)
		binary.BigEndian.PutUint64(bad[128:], offset)
		ownerStatus(t, m, 0x904, bad, 16, 3)
	}
	bad := append([]byte(nil), valid...)
	set(bad[80:], "wq", "log_wq_sz", 7)
	ownerStatus(t, m, 0x904, bad, 16, 3)
	unreadable := queueUMEM(t, m, uid, 0x60002)
	bad = append([]byte(nil), valid...)
	binary.BigEndian.PutUint32(bad[124:], unreadable)
	ownerStatus(t, m, 0x904, bad, 16, 3)
	if len(m.objects) != before {
		t.Fatal("failed creation allocated SQ")
	}
	for _, at := range []int{120, 124} {
		free := steeringRequest(uid, 16)
		copy(free[8:12], valid[at:at+4])
		ownerStatus(t, m, 0xa0a, free, 16, 6)
	}
	freeCQ := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(freeCQ[8:], cqn)
	ownerStatus(t, m, 0x401, freeCQ, 16, 6)
	freeSQ := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(freeSQ[8:], sqn)
	ownerStatus(t, m, 0x906, freeSQ, 16, 0)
	ownerStatus(t, m, 0x401, freeCQ, 16, 0)
	for _, at := range []int{120, 124} {
		free := steeringRequest(uid, 16)
		copy(free[8:12], valid[at:at+4])
		ownerStatus(t, m, 0xa0a, free, 16, 0)
	}
	ownerStatus(t, m, 0x904, valid, 16, 3)
}

func TestDevXQueueWrapCQBackpressureAndWrongUAR(t *testing.T) {
	m, mem, uid, uar, cqn, sqn, _ := devxQueueFixture(t)
	for n := uint32(0); n < 5; n++ {
		at := 0x50000 + int(n%4)*64
		clear(mem.data[at : at+64])
		binary.BigEndian.PutUint16(mem.data[at+1:], uint16(n))
		binary.BigEndian.PutUint32(mem.data[at+4:], sqn<<8|1)
		mem.data[at+11] = 8
		binary.BigEndian.PutUint32(mem.data[0x31004:], n+1)
		if n == 0 {
			ringOwnedSQ(t, m, uar+1, sqn)
			if m.cqs[cqn].producer != 0 {
				t.Fatal("wrong UAR ran SQ")
			}
		}
		ringOwnedSQ(t, m, uar, sqn)
	}
	if m.cqs[cqn].producer != 4 || m.objects[resourceKey{0x904, sqn}].consumer != 4 {
		t.Fatal("CQ full consumed pending WQE")
	}
	binary.BigEndian.PutUint32(mem.data[0x30000:], 4)
	var arm [8]byte
	binary.BigEndian.PutUint32(arm[:], 4)
	binary.BigEndian.PutUint32(arm[4:], cqn)
	if err := m.Write(uint64(uar)<<12|0x20, binary.LittleEndian.Uint64(arm[:]), 8); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.cqs[cqn].producer != 5 || mem.data[0x4003f] != 1 || binary.BigEndian.Uint16(mem.data[0x4003c:]) != 4 {
		t.Fatal("wrapped CQE ordering/owner wrong")
	}
	q := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(q[8:], sqn)
	out := ownerStatus(t, m, 0x907, q, 272, 0)
	if get(out[32:], "sqc", "state") != 1 || binary.BigEndian.Uint32(out[120:]) == 0 {
		t.Fatal("query lost guest UMEM context")
	}
	m.resetResources()
	if len(m.objects) != 0 || len(m.cqs) != 0 || len(m.userMemory) != 0 {
		t.Fatal("reset retained queues")
	}
}

func TestDevXNonWireCQEPublishFailureDoesNotConsumeNOP(t *testing.T) {
	m, mem, uid, uar, cqn, sqn, _ := devxQueueFixture(t)
	binary.BigEndian.PutUint32(mem.data[0x50004:], sqn<<8|1)
	mem.data[0x5000b] = 8
	binary.BigEndian.PutUint32(mem.data[0x31004:], 1)
	mem.failWrite = 0x4003f
	var db [8]byte
	binary.BigEndian.PutUint32(db[4:], sqn<<8|1)
	if err := m.Write(uint64(uar)<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
		t.Fatal(err)
	}
	if err := m.HandleEvents(); err == nil {
		t.Fatal("CQE DMA failure was hidden")
	}
	if m.objects[resourceKey{0x904, sqn}].consumer != 0 || m.cqs[cqn].producer != 0 {
		t.Fatal("failed publication advanced queue")
	}
	mem.failWrite = ^uint64(0)
	state := steeringRequest(uid, 272)
	binary.BigEndian.PutUint32(state[8:], sqn)
	state[8] = 0x30
	mustCommand(t, m, 0x905, state)
	state[8] = 0
	set(state[32:], "sqc", "state", 1)
	mustCommand(t, m, 0x905, state)
	ringOwnedSQ(t, m, uar, sqn)
	if m.objects[resourceKey{0x904, sqn}].consumer != 1 || m.cqs[cqn].producer != 1 {
		t.Fatal("failed publication could not retry")
	}
}

func TestDevXNonWireMalformedWQEsDoNotExecute(t *testing.T) {
	for _, at := range []int{0, 2, 4, 7, 8, 11, 12} {
		t.Run(string(rune('a'+at)), func(t *testing.T) {
			m, mem, _, uar, cqn, sqn, _ := devxQueueFixture(t)
			binary.BigEndian.PutUint32(mem.data[0x50004:], sqn<<8|1)
			mem.data[0x5000b] = 8
			mem.data[0x50000+at] ^= 0x80
			binary.BigEndian.PutUint32(mem.data[0x31004:], 1)
			ringOwnedSQ(t, m, uar, sqn)
			if m.cqs[cqn].producer != 1 || mem.data[0x4003f] != 0xd0 || m.objects[resourceKey{0x904, sqn}].consumer != 0 {
				t.Fatal("malformed WQE consumed or succeeded")
			}
		})
	}
}

func TestDevXNonWireNoncontiguousUMEMRing(t *testing.T) {
	m, mem, uid, uar, cqn, sqn, create := devxQueueFixture(t)
	free := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(free[8:], sqn)
	mustCommand(t, m, 0x906, free)
	reg := steeringRequest(uid, 64)
	binary.BigEndian.PutUint64(reg[40:], 2)
	binary.BigEndian.PutUint64(reg[48:], 0x50001)
	binary.BigEndian.PutUint64(reg[56:], 0x70001)
	ring := mustCommand(t, m, 0xa08, reg)
	binary.BigEndian.PutUint32(create[124:], ring)
	set(create[80:], "wq", "log_wq_sz", 7)
	sqn = mustCommand(t, m, 0x904, create)
	ready := steeringRequest(uid, 272)
	binary.BigEndian.PutUint32(ready[8:], sqn)
	set(ready[32:], "sqc", "state", 1)
	mustCommand(t, m, 0x905, ready)
	for n := 0; n < 65; n++ {
		at := 0x50000 + n*64
		if n == 64 {
			at = 0x70000
		}
		binary.BigEndian.PutUint16(mem.data[at+1:], uint16(n))
		binary.BigEndian.PutUint32(mem.data[at+4:], sqn<<8|1)
		if n == 64 {
			mem.data[at+11] = 8
		}
	}
	binary.BigEndian.PutUint32(mem.data[0x31004:], 65)
	ringOwnedSQ(t, m, uar, sqn)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if m.objects[resourceKey{0x904, sqn}].consumer != 65 || m.cqs[cqn].producer != 1 || binary.BigEndian.Uint16(mem.data[0x4003c:]) != 64 {
		t.Fatalf("UMEM page crossing: consumer=%d producer=%d counter=%d", m.objects[resourceKey{0x904, sqn}].consumer, m.cqs[cqn].producer, binary.BigEndian.Uint16(mem.data[0x4003c:]))
	}
}
