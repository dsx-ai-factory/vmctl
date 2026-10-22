// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func atomicMeterFixture() (*Model, *flowEntry, *meterObject) {
	object := &meterObject{}
	for _, at := range []int{0, 32} {
		object.data[at] = 0xa3
		object.data[at+8], object.data[at+9] = 7, 1 // one packet, no refill
	}
	return &Model{meters: map[uint32]*meterObject{1: object}}, &flowEntry{meter: &meterAction{id: 1}}, object
}

func meterEvaluation(m *Model, entry *flowEntry, now time.Time) (*flowEvaluation, uint32) {
	e := &flowEvaluation{now: now}
	var match [512]byte
	effects := flowWalkEffects{evaluation: e, applyMeters: true}
	effects.apply(m, entry, &match)
	return e, binary.BigEndian.Uint32(match[236:240]) & 3
}

func TestMeterTransactionDiscardAndFinishOnce(t *testing.T) {
	m, entry, object := atomicMeterFixture()
	now := time.Unix(100, 0)
	e, color := meterEvaluation(m, entry, now)
	if color != 2 || !object.credit[0].updated.IsZero() {
		t.Fatal("evaluation changed committed state")
	}
	e.discard()
	e.discard()
	e.commit()
	if !object.credit[0].updated.IsZero() {
		t.Fatal("discarded evaluation committed")
	}
	e, color = meterEvaluation(m, entry, now)
	if color != 2 {
		t.Fatal("discard consumed allowance")
	}
	counter := &flowCounter{}
	e.firstCounter = counter
	e.octets = 64
	e.commit()
	e.commit()
	e.discard()
	if counter.packets != 1 || counter.octets != 64 {
		t.Fatal("completion counted twice")
	}
	e, color = meterEvaluation(m, entry, now)
	defer e.discard()
	if color != 0 {
		t.Fatal("commit failed to consume allowance")
	}
}

func TestMeterTransactionRepeatedSlots(t *testing.T) {
	m, entry, object := atomicMeterFixture()
	e, color := meterEvaluation(m, entry, time.Unix(100, 0))
	defer e.discard()
	if color != 2 {
		t.Fatal("first slot not green")
	}
	var match [512]byte
	effects := flowWalkEffects{evaluation: e, applyMeters: true}
	effects.apply(m, entry, &match)
	if binary.BigEndian.Uint32(match[236:240])&3 != 0 {
		t.Fatal("repeat did not use tentative credits")
	}
	second := &flowEntry{meter: &meterAction{id: 1, index: 1}}
	effects.apply(m, second, &match)
	if binary.BigEndian.Uint32(match[236:240])&3 != 2 {
		t.Fatal("second slot not independent")
	}
	e.commit()
	if object.credit[0].tokens != 0 || object.credit[1].tokens != 0 {
		t.Fatal("slot commit lost")
	}
}

// Exercise the object primitive concurrently with immutable lookup state, not
// the complete model: steering/resource mutation still needs the family guard.
func TestMeterTransactionConcurrentAllowance(t *testing.T) {
	m, entry, object := atomicMeterFixture()
	const workers = 16
	var green atomic.Uint64
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range workers {
		wg.Go(func() {
			<-start
			e, color := meterEvaluation(m, entry, time.Unix(100, 0))
			if color == 2 {
				green.Add(1)
			}
			e.commit()
		})
	}
	close(start)
	wg.Wait()
	if green.Load() != 1 || object.credit[0].tokens != 0 {
		t.Fatalf("allowance consumed %d times", green.Load())
	}
}

func BenchmarkMeterAtomicTransaction(b *testing.B) {
	for _, shared := range []bool{false, true} {
		name := "independent"
		if shared {
			name = "shared"
		}
		b.Run(name, func(b *testing.B) {
			m, entry, _ := atomicMeterFixture()
			b.ReportAllocs()
			b.RunParallel(func(pb *testing.PB) {
				local, rule := m, entry
				if !shared {
					local, rule, _ = atomicMeterFixture()
				}
				for pb.Next() {
					e, _ := meterEvaluation(local, rule, time.Now())
					e.commit()
				}
			})
		})
	}
}

func TestMeterPreparedMaskedUpdatesPreserveOtherSlot(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	pd := mustCommand(t, m, 0x800, make([]byte, 16))
	id := createMeter(t, m, pd, 0)
	sq := &nicObject{context: make([]byte, 256)}
	set(sq.context[48:], "wq", "pd", uint64(pd))
	first := meterWQE(id)
	binary.BigEndian.PutUint64(first[56:64], 0xffffffff00000000)
	second := meterWQE(id)
	binary.BigEndian.PutUint64(second[56:64], 0x00000000ffffffff)
	copy(second[96:128], second[64:96])
	second[105] = 3
	a, valid := m.prepareMeterASO(sq, first)
	if !valid {
		t.Fatal("first update rejected")
	}
	b, valid := m.prepareMeterASO(sq, second)
	if !valid {
		t.Fatal("second update rejected")
	}
	a()
	b()
	object := m.meters[id]
	if object.data[0] != 0xa3 || object.data[9] != 2 || object.data[32] != 0xa3 || object.data[41] != 3 {
		t.Fatalf("masked update overwrote other slot: %x", object.data)
	}
}

func TestDisabledMeterDoesNotReserveOrAllocate(t *testing.T) {
	m, entry, object := atomicMeterFixture()
	object.data[0] = 0
	now := time.Unix(100, 0)
	allocations := testing.AllocsPerRun(100, func() {
		e := flowEvaluation{now: now}
		var match [512]byte
		effects := flowWalkEffects{evaluation: &e, applyMeters: true}
		effects.apply(m, entry, &match)
		if len(e.meters) != 0 || binary.BigEndian.Uint32(match[236:240])&3 != 2 {
			t.Fatal("disabled meter reserved state")
		}
		e.discard()
	})
	if allocations != 0 {
		t.Fatalf("disabled meter allocations=%v", allocations)
	}
	object.data[0] = 0xa3
	e, color := meterEvaluation(m, entry, now)
	defer e.discard()
	if color != 2 {
		t.Fatal("disabled meter consumed allowance")
	}
}
