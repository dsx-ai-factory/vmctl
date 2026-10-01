// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func userCQFixture(t *testing.T) (*Model, *memory, []byte, uint32) {
	t.Helper()
	m, mem := newTestModel(t)
	eq := createTestEQ(t, m)
	uid := uint16(mustCommand(t, m, 0xa04, make([]byte, 64)))
	alloc := make([]byte, 16)
	binary.BigEndian.PutUint16(alloc[2:4], uid)
	uar := mustCommand(t, m, 0x802, alloc)
	um := make([]byte, 64)
	binary.BigEndian.PutUint16(um[2:4], uid)
	binary.BigEndian.PutUint64(um[40:48], 2)
	binary.BigEndian.PutUint64(um[48:56], 0x40003)
	binary.BigEndian.PutUint64(um[56:64], 0x60003)
	id := mustCommand(t, m, 0xa08, um)
	in := make([]byte, 272)
	binary.BigEndian.PutUint16(in[2:4], uid)
	ctx := in[16:80]
	set(ctx, "cqc", "dbr_umem_valid", 1)
	binary.BigEndian.PutUint32(ctx[4:8], id)
	set(ctx, "cqc", "dbr_addr", 64)
	set(ctx, "cqc", "uar_page", uint64(uar))
	set(ctx, "cqc", "c_eqn_or_apu_element", uint64(eq))
	set(ctx, "cqc", "log_cq_size", 2)
	binary.BigEndian.PutUint64(in[80:88], 4096-128)
	binary.BigEndian.PutUint32(in[88:92], id)
	in[92] = 0x80
	return m, mem, in, id
}

func TestUserCQSharedCompletionAndLifetime(t *testing.T) {
	m, mem, in, umem := userCQFixture(t)
	id := mustCommand(t, m, 0x400, in)
	for i := 0; i < 4; i++ {
		var event [64]byte
		event[0] = byte(i + 1)
		if err := m.completePacket(id, event); err != nil {
			t.Fatal(err)
		}
	}
	for i, addr := range []int{0x40f80, 0x40fc0, 0x60000, 0x60040} {
		if mem.data[addr] != byte(i+1) {
			t.Fatalf("completion %d missing at %x", i, addr)
		}
	}
	if available, err := m.cqAvailable(id); err != nil {
		t.Fatal(err)
	} else if available {
		t.Fatal("full CQ accepted")
	}
	binary.BigEndian.PutUint32(mem.data[0x40040:], 4)
	if available, err := m.cqAvailable(id); err != nil {
		t.Fatal(err)
	} else if !available {
		t.Fatal("UMEM consumer ignored")
	}
	req := make([]byte, 16)
	copy(req[2:4], in[2:4])
	binary.BigEndian.PutUint32(req[8:12], umem)
	if out := firmware(t, m, 0xa0a, req, 16); out[0] != 6 {
		t.Fatalf("freed busy UMEM: %x", out)
	}
	binary.BigEndian.PutUint32(req[8:12], id)
	req[3]++
	m.userContexts[binary.BigEndian.Uint16(req[2:4])] = true
	if out := firmware(t, m, 0x401, req, 16); out[0] != 5 {
		t.Fatal("foreign CQ destruction accepted")
	}
	copy(req[2:4], in[2:4])
	mustCommand(t, m, 0x401, req)
	binary.BigEndian.PutUint32(req[8:12], umem)
	mustCommand(t, m, 0xa0a, req)
}

func TestUserCQRejectsInvalidMemory(t *testing.T) {
	for _, name := range []string{"owner", "bounds", "overflow", "write permission", "doorbell bounds", "doorbell permission", "raw physical", "uar owner"} {
		t.Run(name, func(t *testing.T) {
			m, _, in, id := userCQFixture(t)
			switch name {
			case "owner":
				m.userMemory[id].owner++
			case "bounds":
				binary.BigEndian.PutUint64(in[80:88], 8192-64)
			case "overflow":
				binary.BigEndian.PutUint64(in[80:88], ^uint64(0)-127)
			case "write permission":
				m.userMemory[id].pages[1] &^= 2
			case "doorbell bounds":
				set(in[16:80], "cqc", "dbr_addr", 8192)
			case "doorbell permission":
				m.userMemory[id].pages[0] &^= 1
			case "raw physical":
				in[92] = 0
			case "uar owner":
				m.resourceOwners[resourceKey{0x802, get32(in[16:80], "cqc", "uar_page")}] = 0
			}
			if out := firmware(t, m, 0x400, in, 16); out[0] != 3 {
				t.Fatalf("status=%x", out)
			}
			if len(m.cqs) != 0 {
				t.Fatal("invalid request created CQ")
			}
		})
	}
}

func TestUserRQUsesSharedRingAndPinsMemory(t *testing.T) {
	m, mem, cqIn, umem := userCQFixture(t)
	cq := mustCommand(t, m, 0x400, cqIn)
	alloc := make([]byte, 16)
	copy(alloc[2:4], cqIn[2:4])
	pd := mustCommand(t, m, 0x800, alloc)
	in := make([]byte, 272)
	copy(in[2:4], cqIn[2:4])
	ctx := in[32:]
	set(ctx, "rqc", "cqn", uint64(cq))
	wq := ctx[48:]
	for name, val := range map[string]uint64{"wq_type": 1, "pd": uint64(pd), "log_wq_stride": 4, "log_wq_sz": 2, "wq_umem_valid": 1, "dbr_umem_valid": 1, "wq_umem_id": uint64(umem), "dbr_umem_id": uint64(umem), "wq_umem_offset": 512, "dbr_addr": 128} {
		set(wq, "wq", name, val)
	}
	for _, name := range []string{"foreign cq", "foreign pd", "missing UMEM", "doorbell extent", "foreign UMEM"} {
		t.Run(name, func(t *testing.T) {
			bad := append([]byte(nil), in...)
			switch name {
			case "foreign cq":
				m.cqs[cq].owner++
				defer func() { m.cqs[cq].owner-- }()
			case "foreign pd":
				m.resourceOwners[resourceKey{0x800, pd}]++
				defer func() { m.resourceOwners[resourceKey{0x800, pd}]-- }()
			case "missing UMEM":
				set(bad[80:], "wq", "wq_umem_id", 0)
			case "doorbell extent":
				set(bad[80:], "wq", "dbr_addr", 8192)
			case "foreign UMEM":
				m.userMemory[umem].owner++
				defer func() { m.userMemory[umem].owner-- }()
			}
			if out := firmware(t, m, 0x908, bad, 16); out[0] != 3 {
				t.Fatalf("accepted invalid queue: %x", out)
			}
		})
	}
	id := mustCommand(t, m, 0x908, in)
	obj := m.objects[resourceKey{0x908, id}]
	mem.data[0x40200] = 0xab
	var got [1]byte
	if err := m.ringTransfer(obj.ring, 0, got[:], false); err != nil {
		t.Fatal(err)
	}
	if got[0] != 0xab {
		t.Fatal("RQ does not share UMEM DMA path")
	}
	free := make([]byte, 16)
	copy(free[2:4], in[2:4])
	binary.BigEndian.PutUint32(free[8:12], umem)
	if out := firmware(t, m, 0xa0a, free, 16); out[0] != 6 {
		t.Fatal("freed RQ backing memory")
	}
	binary.BigEndian.PutUint32(free[8:12], id)
	mustCommand(t, m, 0x90a, free)
}

func TestUserRQTRejectsForeignReceiveQueue(t *testing.T) {
	m, _, in, _ := userCQFixture(t)
	uid := binary.BigEndian.Uint16(in[2:4])
	m.objects[resourceKey{0x908, 42}] = &nicObject{owner: uid}
	req := make([]byte, 276)
	copy(req[2:4], in[2:4])
	set(req[32:], "rqtc", "rqt_max_size", 1)
	set(req[32:], "rqtc", "rqt_actual_size", 1)
	binary.BigEndian.PutUint32(req[272:], 42)
	id := mustCommand(t, m, 0x916, req)
	m.objects[resourceKey{0x908, 42}].owner++
	if out := firmware(t, m, 0x916, req, 16); out[0] != 3 {
		t.Fatal("accepted foreign RQ")
	}
	free := make([]byte, 16)
	copy(free[2:4], in[2:4])
	binary.BigEndian.PutUint32(free[8:12], id)
	mustCommand(t, m, 0x918, free)
}

func TestUserTIRRejectsForeignDestination(t *testing.T) {
	m, _, in, _ := userCQFixture(t)
	uid := binary.BigEndian.Uint16(in[2:4])
	alloc := make([]byte, 16)
	copy(alloc[2:4], in[2:4])
	td := mustCommand(t, m, 0x816, alloc)
	for _, mode := range []uint64{0, 1} {
		kind := uint16(0x908)
		name := "inline_rqn"
		if mode == 1 {
			kind = 0x916
			name = "indirect_table"
		}
		m.objects[resourceKey{kind, 42}] = &nicObject{owner: uid}
		req := make([]byte, 272)
		copy(req[2:4], in[2:4])
		set(req[32:], "tirc", "transport_domain", uint64(td))
		set(req[32:], "tirc", "disp_type", mode)
		set(req[32:], "tirc", name, 42)
		id := mustCommand(t, m, 0x900, req)
		m.objects[resourceKey{kind, 42}].owner++
		if out := firmware(t, m, 0x900, req, 16); out[0] != 3 {
			t.Fatal("accepted foreign destination")
		}
		free := make([]byte, 16)
		copy(free[2:4], in[2:4])
		binary.BigEndian.PutUint32(free[8:12], id)
		mustCommand(t, m, 0x902, free)
	}
}

func TestUserTIRDefaultReceiveDomain(t *testing.T) {
	m, _, in, _ := userCQFixture(t)
	uid := binary.BigEndian.Uint16(in[2:4])
	m.objects[resourceKey{0x916, 42}] = &nicObject{owner: uid}
	req := make([]byte, 272)
	copy(req[2:4], in[2:4])
	set(req[32:], "tirc", "disp_type", 1)
	set(req[32:], "tirc", "indirect_table", 42)
	mustCommand(t, m, 0x900, req)
	set(req[32:], "tirc", "transport_domain", 63)
	if out := firmware(t, m, 0x900, req, 16); out[0] != 3 {
		t.Fatal("accepted missing nondefault domain")
	}
}

func TestUserSQExecutesThroughSharedCompletion(t *testing.T) {
	m, mem, cqIn, umem := userCQFixture(t)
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
	binary.BigEndian.PutUint32(mem.data[0x40204:], id<<8|1)
	mem.data[0x4020b] = 8
	binary.BigEndian.PutUint32(mem.data[0x40084:], 1)
	if _, err := m.transmit(id, m.objects[resourceKey{0x904, id}]); err != nil {
		t.Fatal(err)
	}
	if m.cqs[cq].producer != 1 || m.objects[resourceKey{0x904, id}].consumer != 1 {
		t.Fatal("shared SQ execution did not complete")
	}
}
