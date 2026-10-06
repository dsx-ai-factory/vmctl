// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"fmt"
	"testing"
)

// This microbenchmark isolates the active-RQT query, not firmware transport or
// rule installation. Synthetic rules are spread across RTCs with 64 rules each.
// A single hit has randomized map traversal order; it is not a worst-case hit.
// Setup uses the production usage-publication helper outside the timer.
func BenchmarkHWSRQTActive(b *testing.B) {
	for _, storage := range []string{"entries", "indexed"} {
		for _, rules := range []int{64, 1024, 16384} {
			for _, query := range []string{"miss", "single-hit", "all-hit"} {
				b.Run(fmt.Sprintf("%s/rules=%d/%s", storage, rules, query), func(b *testing.B) {
					m := &Model{objects: make(map[resourceKey]*nicObject), hwsLeaves: make(map[resourceKey]*hwsLeaf)}
					for i := 0; i < rules; i++ {
						id := uint32(i + 1)
						rqt := uint64(1)
						if query == "all-hit" || query == "single-hit" && i == rules-1 {
							rqt = 2
						}
						ctx := make([]byte, 240)
						set(ctx, "tirc", "disp_type", 1)
						set(ctx, "tirc", "indirect_table", rqt)
						m.objects[resourceKey{0x900, id}] = &nicObject{context: ctx}
						key := resourceKey{hwsRTC, uint32(i/64 + 1)}
						if m.hwsLeaves[key] == nil {
							m.hwsLeaves[key] = &hwsLeaf{entries: make(map[[44]byte]*hwsEntry), indexed: make(map[uint32]*hwsEntry)}
						}
						e := &hwsEntry{flow: flowEntry{kind: 2, destination: id}}
						m.trackHWSRQT(e)
						if storage == "entries" {
							var tag [44]byte
							binary.BigEndian.PutUint32(tag[:], id)
							m.hwsLeaves[key].entries[tag] = e
						} else {
							m.hwsLeaves[key].indexed[id] = e
						}
					}
					want := query != "miss"
					if got := m.hwsRQTActive(2); got != want {
						b.Fatalf("fixture query = %v, want %v", got, want)
					}
					b.ReportAllocs()
					b.ResetTimer()
					for b.Loop() {
						if got := m.hwsRQTActive(2); got != want {
							b.Fatalf("query = %v, want %v", got, want)
						}
					}
				})
			}
		}
	}
}
