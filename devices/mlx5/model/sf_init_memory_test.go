// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"math/bits"
	"testing"
)

func TestSFInitMemoryTracksLifecycleAndCommandAddresses(t *testing.T) {
	m, _ := sfManager(t)
	var segments [MaxSFs]SFInitSegment
	if err := m.ObserveSFInitSegments(func(index int, s SFInitSegment) { segments[index] = s }); err != nil {
		t.Fatal(err)
	}
	check := func(stage string) {
		t.Helper()
		for index, segment := range segments {
			fields := map[uint64]uint32{4: segment.Revision, 0x10: segment.CommandHigh, 0x14: segment.CommandLow, 0x1fc: segment.Initializing}
			for offset := uint64(0); offset < 4096; offset += 4 {
				if got, want := fields[offset], uint32(m.ReadSF(uint64(index)*BARSize+offset, 4)); got != want {
					t.Fatalf("%s SF%d offset %#x: mirror %#x callback %#x", stage, index, offset, got, want)
				}
			}
		}
	}
	check("initial")
	for _, index := range []int{0, 1, MaxSFs - 1} {
		command := sfRequest(uint16(SFBaseID+index), 16)
		mustCommand(t, m, 0x113, command)
		check("allocated")
		mustCommand(t, m, 0x104, command)
		check("active")
		for _, write := range [][2]uint32{{0x10, 0x12345678}, {0x14, 0x98765000}} {
			if err := m.WriteSF(uint64(index)*BARSize+uint64(write[0]), uint64(bits.ReverseBytes32(write[1])), 4); err != nil {
				t.Fatal(err)
			}
			check("queue write")
		}
		child := m.sfs[index].model
		child.Reset()
		check("child reset")
		mustCommand(t, child, 0x104, make([]byte, 16))
		check("in use")
		mustCommand(t, m, 0x105, command)
		check("teardown")
		mustCommand(t, child, 0x105, make([]byte, 16))
		check("disabled")
		mustCommand(t, m, 0x114, command)
		check("deallocated")
		mustCommand(t, m, 0x113, command)
		mustCommand(t, m, 0x104, command)
		check("reallocated")
	}
	m.Reset()
	check("PF reset")
	for _, s := range segments {
		if s != (SFInitSegment{}) {
			t.Fatal("reset retained SF memory")
		}
	}
}
func TestSFInitMemoryObserverValidation(t *testing.T) {
	m, _ := newTestModel(t)
	observer := func(int, SFInitSegment) {}
	const want = "mlx5 SF initialization memory requires one observer on a declared PF"
	if err := m.ObserveSFInitSegments(observer); err == nil || err.Error() != want {
		t.Fatal(err)
	}
	if err := m.DeclareSFs(); err != nil {
		t.Fatal(err)
	}
	if err := m.ObserveSFInitSegments(nil); err == nil || err.Error() != want {
		t.Fatal(err)
	}
	if err := m.ObserveSFInitSegments(observer); err != nil {
		t.Fatal(err)
	}
	if err := m.ObserveSFInitSegments(observer); err == nil || err.Error() != want {
		t.Fatal(err)
	}
}
