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
		m.sfs[i].model = &Model{parent: m, sf: &m.sfs[i], pending: uint64(1) << (i % MSIXVectors)}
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
	m.sfs[0].model.pending = 2
	m.sfs[MaxSFs-1].model.pending = 4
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
