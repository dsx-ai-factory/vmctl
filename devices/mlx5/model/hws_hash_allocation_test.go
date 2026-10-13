// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"hash/crc32"
	"math/bits"
	"testing"
)

func TestHWSHashScratch(t *testing.T) {
	m := &Model{}
	for _, format := range []byte{4, 5} {
		for seed := 0; seed < 256; seed++ {
			var tag [44]byte
			for i := range tag {
				tag[i] = byte((seed + i*17) & 255)
			}
			crc := ^uint32(0)
			if format == 5 {
				crc = crc32.Update(crc, crc32.IEEETable, tag[32:])
			}
			want := bits.ReverseBytes32(^crc32.Update(crc, crc32.IEEETable, tag[:32]))
			if got := m.hashTag(tag, format); got != want {
				t.Fatalf("format%d seed%d hash%x want%x", format, seed, got, want)
			}
		}
		var tag [44]byte
		want := m.hashTag(tag, format)
		if n := testing.AllocsPerRun(1000, func() {
			if m.hashTag(tag, format) != want {
				t.Fatal("unstable hash")
			}
		}); n != 0 {
			t.Errorf("format%d hash: %g allocations", format, n)
		}
	}
}

var hashAllocationSink uint32

func BenchmarkHWSHashScratch(b *testing.B) {
	m := &Model{}
	var tag [44]byte
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		hashAllocationSink = m.hashTag(tag, 5)
	}
}
