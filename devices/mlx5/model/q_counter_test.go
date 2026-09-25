// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
)

// Regression for the stock 7.0 kernel switchdev crash: mlx5_ib's Q-counter
// representor rep_load called ALLOC_Q_COUNTER, got BAD_OP because this
// opcode fell through to the unimplemented default, and the eswitch unwind
// then hit a kernel BUG() tearing down the ETH representor. Without
// max_qp_cnt advertised, mlx5e/mlx5_ib skip Q-counter allocation entirely,
// so this also regresses silently unless the capability is checked.
func TestQCounterAdvertisedAndAllocated(t *testing.T) {
	caps := generalCaps()
	if get(caps[:], "cmd_hca_cap", "max_qp_cnt") == 0 {
		t.Fatal("max_qp_cnt must be advertised or drivers never allocate Q counters")
	}
	m, _ := newTestModel(t)
	m.enabled, m.initialized = true, true
	out := firmware(t, m, opAllocQCounter, make([]byte, 16), 16)
	if out[0] != 0 {
		t.Fatalf("ALLOC_Q_COUNTER: status %x", out[0])
	}
	id := out[11]
	if id == 0 {
		t.Fatal("counter_set_id must be nonzero")
	}
	if len(m.qCounters) != 1 || !m.qCounters[uint32(id)] {
		t.Fatalf("counter %d not tracked: %v", id, m.qCounters)
	}
}

func TestQCounterAllocationExhaustion(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled, m.initialized = true, true
	for i := 0; i < qCounterLimit; i++ {
		if out := firmware(t, m, opAllocQCounter, make([]byte, 16), 16); out[0] != 0 {
			t.Fatalf("allocation %d: status %x", i, out[0])
		}
	}
	if out := firmware(t, m, opAllocQCounter, make([]byte, 16), 16); out[0] != 0xf {
		t.Fatalf("exhausted pool: status %x, want 0xf", out[0])
	}
}

func TestQCounterMalformedAllocRequest(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled, m.initialized = true, true
	in := make([]byte, 16)
	in[15] = 1 // Reserved bytes must stay zero.
	if out := firmware(t, m, opAllocQCounter, in, 16); out[0] != 3 {
		t.Fatalf("nonzero reserved bytes: status %x, want 3", out[0])
	}
}

func TestQCounterDeallocRejectsUnknownID(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled, m.initialized = true, true
	in := make([]byte, 16)
	in[11] = 7
	if out := firmware(t, m, opDeallocQCounter, in, 16); out[0] != 5 {
		t.Fatalf("unknown counter_set_id: status %x, want 5", out[0])
	}
}

func TestQCounterAllocDeallocQueryLifecycle(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled, m.initialized = true, true
	out := firmware(t, m, opAllocQCounter, make([]byte, 16), 16)
	if out[0] != 0 {
		t.Fatalf("alloc: status %x", out[0])
	}
	id := out[11]

	query := make([]byte, 32)
	query[31] = id
	queried := firmware(t, m, opQueryQCounter, query, 256)
	if queried[0] != 0 {
		t.Fatalf("query: status %x", queried[0])
	}
	for i, b := range queried[16:] {
		if b != 0 {
			t.Fatalf("counter byte %d not zero: %x", i, b)
		}
	}

	dealloc := make([]byte, 16)
	dealloc[11] = id
	if out := firmware(t, m, opDeallocQCounter, dealloc, 16); out[0] != 0 {
		t.Fatalf("dealloc: status %x", out[0])
	}
	if len(m.qCounters) != 0 {
		t.Fatalf("counter still tracked after dealloc: %v", m.qCounters)
	}
	// A query for the freed ID must fail once it is no longer allocated.
	if out := firmware(t, m, opQueryQCounter, query, 256); out[0] != 5 {
		t.Fatalf("query after dealloc: status %x, want 5", out[0])
	}
}

func TestQCounterQueryRejectsOtherVportAndAggregate(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled, m.initialized = true, true
	out := firmware(t, m, opAllocQCounter, make([]byte, 16), 16)
	id := out[11]

	otherVport := make([]byte, 32)
	otherVport[8] = 0x80
	otherVport[31] = id
	if out := firmware(t, m, opQueryQCounter, otherVport, 256); out[0] != 3 {
		t.Fatalf("other_vport: status %x, want 3", out[0])
	}

	aggregate := make([]byte, 32)
	aggregate[24] = 0x40
	aggregate[31] = id
	if out := firmware(t, m, opQueryQCounter, aggregate, 256); out[0] != 3 {
		t.Fatalf("aggregate: status %x, want 3", out[0])
	}
}

func TestQCounterUninitializedRejected(t *testing.T) {
	m, _ := newTestModel(t)
	out := firmware(t, m, opAllocQCounter, make([]byte, 16), 16)
	if out[0] != 4 {
		t.Fatalf("uninitialized alloc: status %x, want 4", out[0])
	}
}

// TEARDOWN_HCA must refuse to tear down a function with outstanding Q
// counters, matching every other resource pool in this model.
func TestQCounterBlocksTeardown(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled, m.initialized = true, true
	if out := firmware(t, m, opAllocQCounter, make([]byte, 16), 16); out[0] != 0 {
		t.Fatalf("alloc: status %x", out[0])
	}
	if out := firmware(t, m, 0x103, make([]byte, 16), 16); out[0] != 6 {
		t.Fatalf("teardown with live counter: status %x, want 6", out[0])
	}
}
