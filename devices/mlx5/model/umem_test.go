// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestDEVXUserMemoryLifecycle(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	ctx := firmware(t, m, 0xa04, make([]byte, 64), 16)
	uid := binary.BigEndian.Uint16(ctx[10:12])
	in := make([]byte, 56)
	binary.BigEndian.PutUint16(in[2:4], uid)
	binary.BigEndian.PutUint64(in[40:48], 1)
	binary.BigEndian.PutUint64(in[48:56], 0x20003)
	created := firmware(t, m, 0xa08, in, 16)
	if created[0] != 0 {
		t.Fatalf("create: %x", created)
	}
	id := binary.BigEndian.Uint32(created[8:12])
	memory := m.userMemory[id]
	if memory.owner != uid || memory.pageShift != 12 || memory.pages[0] != 0x20003 {
		t.Fatalf("wrong retained memory: %+v", memory)
	}
	destroyCtx := make([]byte, 16)
	binary.BigEndian.PutUint16(destroyCtx[10:12], uid)
	if got := firmware(t, m, 0xa06, destroyCtx, 16); got[0] != 6 {
		t.Fatal("destroyed owner of live UMEM")
	}
	free := make([]byte, 16)
	copy(free[8:12], created[8:12])
	other := firmware(t, m, 0xa04, make([]byte, 64), 16)
	binary.BigEndian.PutUint16(free[2:4], binary.BigEndian.Uint16(other[10:12]))
	if got := firmware(t, m, 0xa0a, free, 16); got[0] != 5 {
		t.Fatal("another context freed UMEM")
	}
	binary.BigEndian.PutUint16(free[2:4], uid)
	if got := firmware(t, m, 0xa0a, free, 16); got[0] != 0 {
		t.Fatalf("free: %x", got)
	}
	if got := firmware(t, m, 0xa0a, free, 16); got[0] != 5 {
		t.Fatal("double free accepted")
	}
	for range userMemoryLimit {
		if got := firmware(t, m, 0xa08, in, 16); got[0] != 0 {
			t.Fatalf("capacity: %x", got)
		}
	}
	if got := firmware(t, m, 0xa08, in, 16); got[0] != 0xf {
		t.Fatal("unbounded UMEM allocation")
	}
	m.Reset()
	if len(m.userMemory) != 0 {
		t.Fatal("reset retained UMEM")
	}
}

func TestDEVXUserMemoryRejectsMalformedMappings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func([]byte)
	}{
		{"ATS", func(b []byte) { b[32] = 0x80 }},
		{"reserved", func(b []byte) { b[16] = 1 }},
		{"empty", func(b []byte) { clear(b[40:48]) }},
		{"excess", func(b []byte) { binary.BigEndian.PutUint64(b[40:48], 4097) }},
		{"alignment", func(b []byte) { binary.BigEndian.PutUint64(b[48:56], 0x20007) }},
		{"permissions", func(b []byte) { binary.BigEndian.PutUint64(b[48:56], 0x20000) }},
		{"page offset", func(b []byte) { binary.BigEndian.PutUint32(b[36:40], 4096) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := newTestModel(t)
			m.initialized = true
			ctx := firmware(t, m, 0xa04, make([]byte, 64), 16)
			in := make([]byte, 56)
			copy(in[2:4], ctx[10:12])
			binary.BigEndian.PutUint64(in[40:48], 1)
			binary.BigEndian.PutUint64(in[48:56], 0x20003)
			tc.mutate(in)
			if got := firmware(t, m, 0xa08, in, 16); got[0] != 3 {
				t.Fatalf("accepted malformed mapping: %x", got)
			}
			if len(m.userMemory) != 0 {
				t.Fatal("failed registration mutated state")
			}
		})
	}
}
