// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"fmt"
	"testing"
)

func (m *Model) scanActiveSTC(stc *hwsLeaf, offset uint32) bool {
	for key, ste := range m.hwsLeaves {
		if key.kind != hwsSTE || key.id%ste.count != 0 {
			continue
		}
		for _, entry := range ste.slots {
			if entry.stc != stc {
				continue
			}
			for i, used := range entry.offsets {
				if entry.used&(1<<i) != 0 && used == offset {
					return true
				}
			}
		}
	}
	return false
}

func TestSTCUsageLifecycle(t *testing.T) {
	for _, mode := range []string{"delete", "retire", "reset"} {
		t.Run(mode, func(t *testing.T) {
			m, mem, _, _, uar, sq, rtc, stc, _, _, _ := ownedNICGraph(t)
			leaf := m.hwsLeaves[resourceKey{hwsSTC, stc}]
			check := func(want bool) {
				t.Helper()
				got := m.activeSTC(leaf, 1)
				if got != want || got != m.scanActiveSTC(leaf, 1) {
					t.Fatalf("indexed=%v scan=%v want=%v", got, m.scanActiveSTC(leaf, 1), want)
				}
			}
			check(false)
			frame := ethernetFrame()
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 0, false, frame))
			check(true)
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, false, frame))
			check(true)
			switch mode {
			case "delete":
				userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, true, frame))
			case "retire":
				m.retireHWS(hwsRTC, rtc, m.hwsLeaves[resourceKey{hwsRTC, rtc}])
			case "reset":
				m.resetResources()
			}
			check(false)
		})
	}
}
func BenchmarkActiveSTC(b *testing.B) {
	for _, n := range []int{64, 1024, 16384} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			m := &Model{hwsLeaves: map[resourceKey]*hwsLeaf{}}
			stc := &hwsLeaf{}
			ste := &hwsLeaf{count: 1, slots: map[uint32]*hwsEntry{}}
			m.hwsLeaves[resourceKey{hwsSTE, 1}] = ste
			for i := 0; i < n; i++ {
				e := &hwsEntry{stc: stc, used: 3, offsets: [5]uint32{1, 1}}
				ste.slots[uint32(i)] = e
				m.trackSTC(e)
			}
			for _, scan := range []bool{false, true} {
				b.Run(fmt.Sprint("scan=", scan), func(b *testing.B) {
					b.ReportAllocs()
					for b.Loop() {
						var active bool
						if scan {
							active = m.scanActiveSTC(stc, 2)
						} else {
							active = m.activeSTC(stc, 2)
						}
						if active {
							b.Fatal("unexpected hit")
						}
					}
				})
			}
		})
	}
}

func assertSTCUsageMatchesScan(t *testing.T, m *Model) {
	t.Helper()
	for key, leaf := range m.hwsLeaves {
		if key.kind != hwsSTC {
			continue
		}
		for offset := uint32(0); offset < leaf.count; offset++ {
			if got, want := m.activeSTC(leaf, offset), m.scanActiveSTC(leaf, offset); got != want {
				t.Fatalf("STC %d offset %d indexed=%v scan=%v", key.id, offset, got, want)
			}
		}
	}
}
