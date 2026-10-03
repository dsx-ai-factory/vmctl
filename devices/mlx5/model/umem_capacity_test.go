// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestUserMemoryHighIDQueueDMA(t *testing.T) {
	m, mem, cqIn, umem := userCQFixture(t)
	uid := binary.BigEndian.Uint16(cqIn[2:4])
	for len(m.userMemory) < 255 {
		queueUMEM(t, m, uid, 0x70003)
	}
	high := steeringRequest(uid, 64)
	binary.BigEndian.PutUint64(high[40:], 2)
	binary.BigEndian.PutUint64(high[48:], 0x40003)
	binary.BigEndian.PutUint64(high[56:], 0x60003)
	umem = mustCommand(t, m, 0xa08, high)
	if umem != 256 {
		t.Fatalf("high ID = %d", umem)
	}
	binary.BigEndian.PutUint32(cqIn[20:24], umem)
	binary.BigEndian.PutUint32(cqIn[88:92], umem)
	cq := mustCommand(t, m, 0x400, cqIn)
	alloc := make([]byte, 16)
	copy(alloc[2:4], cqIn[2:4])
	pd := mustCommand(t, m, 0x800, alloc)
	in := make([]byte, 272)
	copy(in[2:4], cqIn[2:4])
	ctx := in[32:]
	set(ctx, "sqc", "cqn", uint64(cq))
	wq := ctx[48:]
	for name, val := range map[string]uint64{"wq_type": 1, "pd": uint64(pd), "uar_page": get(cqIn[16:80], "cqc", "uar_page"), "log_wq_stride": 6, "log_wq_sz": 2, "wq_umem_valid": 1, "dbr_umem_valid": 1, "wq_umem_id": uint64(umem), "dbr_umem_id": uint64(umem), "wq_umem_offset": 512, "dbr_addr": 128} {
		set(wq, "wq", name, val)
	}
	id := mustCommand(t, m, 0x904, in)
	transition := make([]byte, 272)
	copy(transition[2:4], in[2:4])
	binary.BigEndian.PutUint32(transition[8:12], id)
	set(transition[32:], "sqc", "state", 1)
	mustCommand(t, m, 0x905, transition)
	for i := 0x40f80; i < 0x40fc0; i++ {
		mem.data[i] = 0xff
	}
	binary.BigEndian.PutUint32(mem.data[0x40204:], id<<8|1)
	mem.data[0x4020b] = 8
	binary.BigEndian.PutUint32(mem.data[0x40084:], 1)
	if _, err := m.transmit(id, m.objects[resourceKey{0x904, id}]); err != nil {
		t.Fatal(err)
	}
	if m.cqs[cq].producer != 1 || m.objects[resourceKey{0x904, id}].consumer != 1 {
		t.Fatal("shared SQ execution did not complete")
	}
	if mem.data[0x40fbf] != 0 {
		t.Fatal("NOP CQE opcode wrong")
	}
	free := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(free[8:], umem)
	ownerStatus(t, m, 0xa0a, free, 16, 6)
	binary.BigEndian.PutUint32(free[8:], id)
	mustCommand(t, m, 0x906, free)
	binary.BigEndian.PutUint32(free[8:], umem)
	ownerStatus(t, m, 0xa0a, free, 16, 6) // CQ still pins the high registration.
	binary.BigEndian.PutUint32(free[8:], cq)
	mustCommand(t, m, 0x401, free)
	binary.BigEndian.PutUint32(free[8:], umem)
	mustCommand(t, m, 0xa0a, free)
	if got := mustCommand(t, m, 0xa08, high); got != 256 {
		t.Fatalf("reuse=%d", got)
	}
}

func TestUserMemory256SharedCapacity(t *testing.T) {
	m, _ := sfManager(t)
	a, b := steeringUID(t, m), steeringUID(t, m)
	for i := 1; i <= 256; i++ {
		uid := a
		if i%2 == 0 {
			uid = b
		}
		if got := queueUMEM(t, m, uid, 0x70003); got != uint32(i) {
			t.Fatalf("ID=%d want%d", got, i)
		}
	}
	in := steeringRequest(a, 56)
	binary.BigEndian.PutUint64(in[40:], 1)
	binary.BigEndian.PutUint64(in[48:], 0x70003)
	ownerStatus(t, m, 0xa08, in, 16, 0xf)
	binary.BigEndian.PutUint16(in[2:], b)
	ownerStatus(t, m, 0xa08, in, 16, 0xf)
	free := steeringRequest(a, 16)
	binary.BigEndian.PutUint32(free[8:], 256)
	ownerStatus(t, m, 0xa0a, free, 16, 5)
	binary.BigEndian.PutUint16(free[2:], b)
	mustCommand(t, m, 0xa0a, free)
	bad := append([]byte(nil), in...)
	binary.BigEndian.PutUint64(bad[48:], 0x70000)
	ownerStatus(t, m, 0xa08, bad, 16, 3)
	if len(m.userMemory) != 255 {
		t.Fatal("invalid mapping consumed quota")
	}
	if got := mustCommand(t, m, 0xa08, in); got != 256 {
		t.Fatalf("reuse=%d", got)
	}
	m.Reset()
	if len(m.userMemory) != 0 {
		t.Fatal("reset retained mappings")
	}
}
