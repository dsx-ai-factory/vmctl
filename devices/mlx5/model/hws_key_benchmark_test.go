// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

type keyBenchFixture struct {
	name    string
	format  byte
	def     hwsLeaf
	matches [64][512]byte
}

// Synthetic selector shapes, not a claim that these are the live DPF definers.
// Parsing, rule installation, hashing, and map lookup are outside the timer.
func keyBenchFixtures() []keyBenchFixture {
	var fixtures []keyBenchFixture
	for _, spec := range []struct {
		name                  string
		family, proto, format byte
		words                 []byte
		masked                bool
	}{
		{"metadata", 4, 6, 4, []byte{148}, false},
		{"ipv4_tcp", 4, 6, 4, []byte{64, 65, 24, 148}, false},
		{"ipv4_udp_masked", 4, 17, 4, []byte{64, 65, 24, 148}, true},
		{"ipv6_tcp", 6, 6, 4, []byte{68, 69, 70, 71, 24, 148}, false},
		{"ipv6_jumbo", 6, 6, 5, []byte{68, 69, 70, 71, 76, 77, 78, 79, 24}, false},
	} {
		f := keyBenchFixture{name: spec.name, format: spec.format}
		// Six regular DW selectors, followed by three jumbo DW selectors.
		positions := []int{38, 39, 32, 33, 34, 35, 43, 36, 37}
		for i, src := range spec.words {
			f.def.context[positions[i]] = src
			for j := 0; j < 4; j++ {
				at := 96 + i*4 + j
				if i >= 6 {
					at = 84 + (i-6)*4 + j
				}
				f.def.context[at] = 0xff
				if spec.masked {
					f.def.context[at] = []byte{0xff, 0xf0, 0x0f, 0}[j]
				}
			}
		}
		// Byte selectors exercise translated header types and source GVMI too.
		for i, src := range []byte{9, 12, 57, 58, 59, 114, 115, 8} {
			positions := []int{52, 53, 54, 55, 48, 49, 50, 51}
			f.def.context[positions[i]] = src
			mask := byte(0xff)
			switch src {
			case 9:
				mask = 0x3f
			case 12:
				mask = 0xf0
			case 8:
				mask = 0x10
			}
			if spec.name != "metadata" {
				f.def.context[120+i] = mask
			}
		}
		for i := range f.matches {
			p := &f.matches[i]
			set(p[:], "fte_match_set_lyr_2_4", "ip_version", uint64(spec.family))
			set(p[:], "fte_match_set_lyr_2_4", "ip_protocol", uint64(spec.proto))
			set(p[:], "fte_match_set_lyr_2_4", "ttl_hoplimit", 64)
			set(p[:], "fte_match_set_lyr_2_4", "ip_dscp", uint64(i&63))
			set(p[:], "fte_match_set_lyr_2_4", "ip_ecn", uint64(i&3))
			set(p[64:], "fte_match_set_misc", "source_port", 0xffff)
			for j := 32; j < 64; j++ {
				p[j] = byte(i*13 + j)
			}
			binary.BigEndian.PutUint16(p[20:22], uint16(20000+i))
			binary.BigEndian.PutUint16(p[22:24], 5202)
			copy(p[28:32], p[20:24])
			binary.BigEndian.PutUint32(p[236:240], uint32(i+1))
		}
		fixtures = append(fixtures, f)
	}
	return fixtures
}

// This guard runs outside the timer and checks every input in the working set.
// Both variants must produce the same keys; regular keys must retain zero tail.
func checkKeyBenchFixture(tb testing.TB, m *Model, f *keyBenchFixture) {
	tb.Helper()
	for _, match := range f.matches {
		want, err := m.selectTagFormatBaseline(&f.def, match, f.format)
		if err != nil {
			tb.Fatal(err)
		}
		got, err := m.selectTagFormat(&f.def, match, f.format)
		if err != nil {
			tb.Fatal(err)
		}
		if got != want {
			tb.Fatalf("%s key mismatch: got %x want %x", f.name, got, want)
		}
		if f.format == 4 {
			for _, v := range got[32:] {
				if v != 0 {
					tb.Fatal("regular key has nonzero jumbo tail")
				}
			}
		}
	}
}

func TestKeyBenchmarkEquivalence(t *testing.T) {
	m := &Model{}
	for _, f := range keyBenchFixtures() {
		t.Run(f.name, func(t *testing.T) { checkKeyBenchFixture(t, m, &f) })
	}
}

var keyBenchmarkResult [44]byte

func BenchmarkHWSKeyConstruction(b *testing.B) {
	m := &Model{}
	for _, f := range keyBenchFixtures() {
		for _, variant := range []string{"baseline", "current"} {
			b.Run(f.name+"/"+variant, func(b *testing.B) {
				checkKeyBenchFixture(b, m, &f)
				b.ReportAllocs()
				var tag [44]byte
				var err error
				i := 0
				if variant == "baseline" {
					for b.Loop() {
						tag, err = m.selectTagFormatBaseline(&f.def, f.matches[i&63], f.format)
						if err != nil {
							b.Fatal(err)
						}
						i++
					}
				} else {
					for b.Loop() {
						tag, err = m.selectTagFormat(&f.def, f.matches[i&63], f.format)
						if err != nil {
							b.Fatal(err)
						}
						i++
					}
				}
				keyBenchmarkResult = tag
			})
		}
	}
}
