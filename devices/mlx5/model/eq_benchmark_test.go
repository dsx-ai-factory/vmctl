// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"strconv"
	"testing"
)

func TestMSIXPendingAggregatesEverySFWithoutConsumingVFInterrupts(t *testing.T) {
	m := &Model{sfSupported: true, pending: 1}
	for i := range MaxSFs {
		m.sfs[i].model = &Model{parent: m, function: SFBaseID + uint16(i), sf: &m.sfs[i]}
		m.sfs[i].model.notifyEQ(&eventQueue{vector: uint(i), producer: 1, armed: true})
	}
	vf := &Model{parent: m, pending: 8}
	m.vfs[0] = vf
	if got := m.MSIXPending(); got != (uint64(1)<<MaxSFs)-1 {
		t.Fatalf("aggregated interrupts: %x", got)
	}
	if m.MSIXPending() != 0 {
		t.Fatal("interrupts delivered twice")
	}
	for i := range m.sfs {
		if m.sfs[i].model.MSIXPending() != 0 {
			t.Fatalf("SF %d retained a delivered interrupt", i)
		}
	}
	if vf.MSIXPending() != 8 || vf.MSIXPending() != 0 {
		t.Fatal("PF consumed the VF's independent interrupt")
	}
	// A child reset cancels only that child's pending bits before the PF read.
	m.sfs[0].model.notifyEQ(&eventQueue{vector: 1, producer: 1, armed: true})
	m.sfs[MaxSFs-1].model.notifyEQ(&eventQueue{vector: 2, producer: 1, armed: true})
	m.sfs[0].model.Reset()
	if m.MSIXPending() != 4 {
		t.Fatal("child reset lost a sibling's interrupt")
	}
}

func BenchmarkMSIXPending(b *testing.B) {
	for _, count := range []int{0, 16, MaxSFs} {
		b.Run(strconv.Itoa(count), func(b *testing.B) {
			m := &Model{sfSupported: count != 0}
			for i := range count {
				m.sfs[i].model = &Model{parent: m, sf: &m.sfs[i]}
			}
			b.ReportAllocs()
			for b.Loop() {
				m.MSIXPending()
			}
		})
	}
}

func TestMSIXCollectsAllSFWordsInOnePass(t *testing.T) {
	m := &Model{sfSupported: true}
	child := &Model{parent: m, function: SFBaseID, sf: &m.sfs[0]}
	m.sfs[0].model = child
	for _, v := range []uint{3, 65, 130, 227} {
		child.notifyEQ(&eventQueue{vector: v, producer: 1, armed: true})
	}
	if got := m.MSIXPendingWord(0); got != 8 {
		t.Fatalf("low word: %x", got)
	}
	// One collection drains every child word into the PF pending bitmap.
	if child.pending != 0 || child.pendingHigh != [3]uint64{} {
		t.Fatal("SF words were not collected together")
	}
	child.notifyEQ(&eventQueue{vector: 66, producer: 1, armed: true})
	for word, want := range map[uint32]uint64{1: 6, 2: 4, 3: 1 << 35} {
		if got := m.MSIXPendingWord(word); got != want {
			t.Fatalf("word %d: %x want %x", word, got, want)
		}
		if got := m.MSIXPendingWord(word); got != 0 {
			t.Fatalf("repeated word %d: %x", word, got)
		}
	}
}

func BenchmarkMSIXPendingAllWords(b *testing.B) {
	m := &Model{sfSupported: true}
	for i := range MaxSFs {
		m.sfs[i].model = &Model{parent: m, function: SFBaseID + uint16(i), sf: &m.sfs[i]}
	}
	b.ReportAllocs()
	for b.Loop() {
		for word := uint32(0); word < 4; word++ {
			m.MSIXPendingWord(word)
		}
	}
}
