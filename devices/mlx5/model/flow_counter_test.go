// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

func TestFlowCounterBulkAllocationQueryAndLifetime(t *testing.T) {
	m, _, _ := packetFixture(t)
	alloc := make([]byte, 16)
	single := mustCommand(t, m, 0x939, alloc)
	alloc[15] = 1 // Supported 128-counter allocation bit.
	bulk := mustCommand(t, m, 0x939, alloc)
	if bulk%128 != 0 || len(m.flowCounters) != 129 {
		t.Fatalf("bulk=%d counters=%d", bulk, len(m.flowCounters))
	}
	m.flowCounters[single].packets = 5
	m.flowCounters[bulk+3].packets, m.flowCounters[bulk+3].octets = 7, 420
	query := make([]byte, 32)
	binary.BigEndian.PutUint16(query[26:], 4)
	// Driver bulk reads align the first counter down to a multiple of four.
	// Unallocated neighboring slots must not invalidate a live counter's read.
	out := firmware(t, m, 0x93b, query, 80)
	if out[0] != 0 || binary.BigEndian.Uint64(out[16+int(single)*16:]) != 5 || binary.BigEndian.Uint64(out[16:24]) != 0 {
		t.Fatalf("aligned sparse query: %x", out)
	}
	binary.BigEndian.PutUint32(query[28:], bulk)
	query[24] = 0x80
	out = firmware(t, m, 0x93b, query, 80)
	if out[0] != 0 || binary.BigEndian.Uint64(out[64:72]) != 7 || binary.BigEndian.Uint64(out[72:80]) != 420 || m.flowCounters[bulk+3].packets != 0 {
		t.Fatalf("bulk query and clear: %x", out)
	}
	free := make([]byte, 16)
	binary.BigEndian.PutUint32(free[8:], bulk+3)
	if out := firmware(t, m, 0x93a, free, 16); out[0] != 5 {
		t.Fatal("freed a counter inside an allocation")
	}
	m.tables[1] = &flowTable{entries: map[uint32]*flowEntry{1: {counter: bulk + 3}}}
	binary.BigEndian.PutUint32(free[8:], bulk)
	if out := firmware(t, m, 0x93a, free, 16); out[0] != 6 || len(m.flowCounters) != 129 {
		t.Fatal("freed a referenced bulk allocation")
	}
	delete(m.tables, 1)
	mustCommand(t, m, 0x93a, free)
	if len(m.flowCounters) != 1 || m.flowCounters[single].packets != 5 {
		t.Fatal("bulk cleanup damaged another allocation")
	}
}

func TestFlowCounterBulkBoundsAndAtomicErrors(t *testing.T) {
	m, _, _ := packetFixture(t)
	alloc := make([]byte, 16)
	alloc[15] = 1
	first := mustCommand(t, m, 0x939, alloc)
	for i := 1; i < flowCounterLimit/flowCounterBulk; i++ {
		mustCommand(t, m, 0x939, alloc)
	}
	if out := firmware(t, m, 0x939, alloc, 16); out[0] != 0xf || len(m.flowCounters) != flowCounterLimit {
		t.Fatal("bulk allocation exceeded capacity")
	}
	m.flowCounters[first].packets = 9
	query := make([]byte, 32)
	binary.BigEndian.PutUint32(query[28:], first)
	binary.BigEndian.PutUint16(query[26:], flowCounterBulk)
	query[24] = 0x80
	if out := firmware(t, m, 0x93b, query, 32); out[0] != 0x51 || m.flowCounters[first].packets != 9 {
		t.Fatal("short bulk output changed counters")
	}
	binary.BigEndian.PutUint16(query[26:], flowCounterBulk+1)
	if out := firmware(t, m, 0x93b, query, 4112); out[0] != 3 || m.flowCounters[first].packets != 9 {
		t.Fatal("oversized bulk query changed counters")
	}
	binary.BigEndian.PutUint16(query[26:], 4)
	binary.BigEndian.PutUint32(query[28:], 0xfffffffc)
	if out := firmware(t, m, 0x93b, query, 80); out[0] != 3 || m.flowCounters[first].packets != 9 {
		t.Fatal("wrapped bulk query range was accepted")
	}
	manager, _ := sfManager(t)
	caps := manager.maximumCaps()
	if get(caps[:], "cmd_hca_cap", "flow_counter_bulk_alloc") != 1 || get(caps[:], "cmd_hca_cap", "log_max_flow_counter_bulk") != 7 {
		t.Fatal("driver cannot discover implemented bulk counter operations")
	}
}
