// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"strconv"
	"testing"
)

func benchFlowGroup(mask []byte) *flowGroup {
	return &flowGroup{mask: mask, words: significantWords(mask)}
}

// benchFlowTable builds a table with `rules` entries in one group, mimicking
// a real switchdev source-port/SQN rule: only the 4-byte SQN at offset 64
// and 2-byte source port at offset 70 are masked, matching switchTestRule's
// real-world layout (512-byte match_criteria, 6 significant bytes, both
// within the same 8-byte word). The benchmarked lookup always matches the
// LAST entry, the worst case for a linear scan that only exits early on
// mismatch.
func benchFlowTable(rules int) (*Model, [512]byte) {
	mask := make([]byte, 512)
	binary.BigEndian.PutUint32(mask[64:], 0xffffffff)
	binary.BigEndian.PutUint16(mask[70:], 0xffff)

	entries := make(map[uint32]*flowEntry, rules)
	indices := make([]uint32, rules)
	for i := 0; i < rules; i++ {
		value := make([]byte, 512)
		binary.BigEndian.PutUint32(value[64:], uint32(i))
		binary.BigEndian.PutUint16(value[70:], uint16(i))
		entries[uint32(i)] = &flowEntry{group: 0, value: value, destination: uint32(i)}
		indices[i] = uint32(i)
	}
	m := &Model{tables: map[uint32]*flowTable{
		1: {
			kind:    4,
			context: make([]byte, 40),
			groups:  map[uint32]*flowGroup{0: benchFlowGroup(mask)},
			entries: entries,
			indices: indices,
		},
	}}
	var match [512]byte
	binary.BigEndian.PutUint32(match[64:], uint32(rules-1))
	binary.BigEndian.PutUint16(match[70:], uint16(rules-1))
	return m, match
}

// benchFlowTableDense is the worst case for the word-skip: every byte of the
// mask is significant, so every one of the 64 words must be visited.
func benchFlowTableDense(rules int) (*Model, [512]byte) {
	mask := make([]byte, 512)
	for i := range mask {
		mask[i] = 0xff
	}
	entries := make(map[uint32]*flowEntry, rules)
	indices := make([]uint32, rules)
	for i := 0; i < rules; i++ {
		value := make([]byte, 512)
		binary.BigEndian.PutUint32(value[508:], uint32(i))
		entries[uint32(i)] = &flowEntry{group: 0, value: value, destination: uint32(i)}
		indices[i] = uint32(i)
	}
	m := &Model{tables: map[uint32]*flowTable{
		1: {
			kind:    4,
			context: make([]byte, 40),
			groups:  map[uint32]*flowGroup{0: benchFlowGroup(mask)},
			entries: entries,
			indices: indices,
		},
	}}
	var match [512]byte
	binary.BigEndian.PutUint32(match[508:], uint32(rules-1))
	return m, match
}

// benchFlowTableScattered spreads significant bytes across 5 widely separated
// 8-byte words out of 64 (offsets 0, 128, 256, 384, 504), mimicking a rule
// that matches several distinct header regions (e.g. ethertype, an outer L3
// field, an outer L4 field, and SQN/source port) rather than one cluster.
func benchFlowTableScattered(rules int) (*Model, [512]byte) {
	words := []int{0, 128, 256, 384, 504}
	mask := make([]byte, 512)
	for _, w := range words {
		binary.BigEndian.PutUint64(mask[w:], 0xffffffffffffffff)
	}
	entries := make(map[uint32]*flowEntry, rules)
	indices := make([]uint32, rules)
	for i := 0; i < rules; i++ {
		value := make([]byte, 512)
		binary.BigEndian.PutUint64(value[words[len(words)-1]:], uint64(i))
		entries[uint32(i)] = &flowEntry{group: 0, value: value, destination: uint32(i)}
		indices[i] = uint32(i)
	}
	m := &Model{tables: map[uint32]*flowTable{
		1: {
			kind:    4,
			context: make([]byte, 40),
			groups:  map[uint32]*flowGroup{0: benchFlowGroup(mask)},
			entries: entries,
			indices: indices,
		},
	}}
	var match [512]byte
	binary.BigEndian.PutUint64(match[words[len(words)-1]:], uint64(rules-1))
	return m, match
}

func BenchmarkLookupFlowSparseMask(b *testing.B) {
	for _, rules := range []int{1, 4, 16, 64} {
		b.Run(strconv.Itoa(rules)+"rules", func(b *testing.B) {
			m, match := benchFlowTable(rules)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if hit, err := m.lookupFlow(1, match); err != nil || hit == nil {
					b.Fatal("expected a match")
				}
			}
		})
	}
}

func BenchmarkLookupFlowDenseMask(b *testing.B) {
	for _, rules := range []int{1, 4, 16, 64} {
		b.Run(strconv.Itoa(rules)+"rules", func(b *testing.B) {
			m, match := benchFlowTableDense(rules)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if hit, err := m.lookupFlow(1, match); err != nil || hit == nil {
					b.Fatal("expected a match")
				}
			}
		})
	}
}

func BenchmarkLookupFlowScatteredMask(b *testing.B) {
	for _, rules := range []int{1, 4, 16, 64} {
		b.Run(strconv.Itoa(rules)+"rules", func(b *testing.B) {
			m, match := benchFlowTableScattered(rules)
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				if hit, err := m.lookupFlow(1, match); err != nil || hit == nil {
					b.Fatal("expected a match")
				}
			}
		})
	}
}
