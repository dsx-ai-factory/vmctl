// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"math/rand/v2"
	"testing"
)

func assertTagPlanEquivalent(t *testing.T, m *Model, def *hwsLeaf, match [512]byte, format byte) {
	t.Helper()
	want, werr := m.selectTagFormatBaseline(def, match, format)
	got, gerr := m.selectTagFormat(def, match, format)
	if (werr == nil) != (gerr == nil) {
		t.Fatalf("format %d errors: got %v want %v", format, gerr, werr)
	}
	if werr != nil && werr.Error() != gerr.Error() {
		t.Fatalf("diagnostic changed: got %v want %v", gerr, werr)
	}
	if got != want {
		t.Fatalf("format %d key: got %x want %x", format, got, want)
	}
}

func TestDirectTagEverySelector(t *testing.T) {
	m := &Model{}
	rng := rand.New(rand.NewPCG(41, 72))
	for _, format := range []byte{4, 5} {
		for src := 0; src < 1024; src++ {
			for _, protocol := range []struct{ family, proto uint64 }{{0, 0}, {4, 6}, {4, 17}, {6, 6}, {6, 17}, {4, 1}, {6, 58}, {4, 50}, {6, 51}} {
				var match [512]byte
				for i := range match {
					match[i] = byte(rng.Uint32())
				}
				for _, at := range []int{0, 128} {
					set(match[at:], "fte_match_set_lyr_2_4", "ip_version", protocol.family)
					set(match[at:], "fte_match_set_lyr_2_4", "ip_protocol", protocol.proto)
				}
				set(match[64:], "fte_match_set_misc", "source_port", 0xffff)
				def := &hwsLeaf{}
				maskAt := 96 + src%4
				if format == 4 {
					def.context[38] = byte(src / 4)
				} else {
					def.context[43] = byte(src / 4)
					maskAt = 84 + src%4
				}
				// Full masks exercise exact errors for unsupported bits; supported and
				// partial masks exercise computed values and the zero-masked path.
				for _, mask := range []byte{0xff, selectorMaskBaseline(src), selectorMaskBaseline(src) & 0x5a, 0} {
					def.context[maskAt] = mask
					assertTagPlanEquivalent(t, m, def, match, format)
				}
			}
		}
	}
}

func TestDirectTagMixedSelectorsAndContextChanges(t *testing.T) {
	m := &Model{}
	rng := rand.New(rand.NewPCG(12, 93))
	def := &hwsLeaf{}
	for iteration := 0; iteration < 3000; iteration++ {
		var match [512]byte
		for i := range match {
			match[i] = byte(rng.Uint32())
		}
		for i := range def.context {
			def.context[i] = byte(rng.Uint32())
		}
		format := byte(4 + iteration%2)
		if format == 4 {
			clear(def.context[84:96])
		}
		// Use supported full-word offsets to also exercise merged copy spans.
		words := []byte{0, 8, 24, 64, 65, 68, 69, 70, 71, 76, 77, 78, 79, 142, 143, 144, 145, 146, 147, 148, 149}
		for _, at := range []int{35, 34, 33, 32, 39, 38, 43, 36, 37} {
			def.context[at] = words[rng.IntN(len(words))]
		}
		for _, at := range []int{51, 50, 49, 48, 55, 54, 53, 52} {
			def.context[at] = []byte{8, 9, 12, 25, 28, 57, 58, 59, 114, 115}[rng.IntN(10)]
		}
		if iteration%3 == 0 {
			set(match[64:], "fte_match_set_misc", "source_port", 0xffff)
		}
		assertTagPlanEquivalent(t, m, def, match, format)
	}
	for _, format := range []byte{0, 3, 4, 5, 6, 255} {
		assertTagPlanEquivalent(t, m, nil, [512]byte{}, format)
	}
}

func TestDirectTagPlanCombinesCopies(t *testing.T) {
	def := &hwsLeaf{}
	def.context[38] = 64
	def.context[39] = 65
	for i := 96; i < 104; i++ {
		def.context[i] = 0xff
	}
	p := compileTagPlan(def.context, 4)
	if len(p.ops) != 2 || p.ops[0].size != 4 || p.ops[1].size != 4 {
		t.Fatalf("IPv4 address spans: %+v", p.ops)
	}
	// Contiguous IPv6 words become a single 16-byte copy.
	for i, at := range []int{38, 39, 32, 33} {
		def.context[at] = byte(68 + i)
	}
	for i := 96; i < 112; i++ {
		def.context[i] = 0xff
	}
	p = compileTagPlan(def.context, 4)
	if len(p.ops) != 1 || p.ops[0].size != 16 || p.ops[0].kind != tagIPv6 {
		t.Fatalf("IPv6 address span: %+v", p.ops)
	}
}

func TestDirectTagFreshTrivialDefiner(t *testing.T) {
	m := &Model{}
	var match [512]byte
	for i := range match {
		match[i] = 0xff
	}
	for _, format := range []byte{4, 5} {
		assertTagPlanEquivalent(t, m, m.rtcDefiner(0, 0), match, format)
		allocations := testing.AllocsPerRun(1000, func() {
			tag, err := m.selectTagFormat(m.rtcDefiner(0, 0), match, format)
			if err != nil {
				t.Fatal(err)
			}
			if tag != [44]byte{} {
				t.Fatal("trivial definer produced nonzero key")
			}
		})
		baseline := testing.AllocsPerRun(1000, func() {
			_, err := m.selectTagFormatBaseline(m.rtcDefiner(0, 0), match, format)
			if err != nil {
				t.Fatal(err)
			}
		})
		if allocations > baseline {
			t.Fatalf("fresh trivial definer allocated %g times per lookup; baseline %g", allocations, baseline)
		}
	}
}

// Unlike installed definers, firmware ID0 returns a new descriptor per lookup.
func BenchmarkHWSTrivialKey(b *testing.B) {
	m := &Model{}
	var match [512]byte
	for _, variant := range []string{"baseline", "current"} {
		b.Run(variant, func(b *testing.B) {
			b.ReportAllocs()
			for b.Loop() {
				def := m.rtcDefiner(0, 0)
				var tag [44]byte
				var err error
				if variant == "baseline" {
					tag, err = m.selectTagFormatBaseline(def, match, 4)
				} else {
					tag, err = m.selectTagFormat(def, match, 4)
				}
				if err != nil {
					b.Fatal(err)
				}
				keyBenchmarkResult = tag
			}
		})
	}
}
