// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"testing"
	"time"
)

func allocationWalkModel() (*Model, *flowEntry) {
	hit := &flowEntry{action: 1}
	return &Model{tables: map[uint32]*flowTable{1: {
		groups:  map[uint32]*flowGroup{0: {}},
		entries: map[uint32]*flowEntry{0: hit}, indices: []uint32{0},
	}}}, hit
}

func TestFlowWalkMatchAllocation(t *testing.T) {
	m, want := allocationWalkModel()
	var input [512]byte
	input[236] = 37
	for _, packet := range []*flowPacket{nil, {}} {
		allocs := testing.AllocsPerRun(1000, func() {
			hit, match, end, err := m.walkPacketFlowResult(1, input, nil, packet)
			if err != nil || hit != want || match != input || end != flowHit {
				t.Fatalf("walk result: hit=%p match=%v end=%v err=%v", hit, match == input, end, err)
			}
		})
		if allocs != 0 {
			t.Errorf("packet=%t: walk allocated %.0f objects; want stack-owned match buffer", packet != nil, allocs)
		}
	}
}

var flowWalkBenchmarkHit *flowEntry
var flowWalkBenchmarkMatch [512]byte
var flowWalkBenchmarkEvaluation *flowEvaluation

func BenchmarkFlowWalkAllocation(b *testing.B) {
	m, _ := allocationWalkModel()
	packet := &flowPacket{frame: make([]byte, 64)}
	now := time.Unix(1, 0)
	b.Run("lookup", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			hit, match, _, err := m.walkFlowResult(1, [512]byte{}, nil)
			if err != nil {
				b.Fatal(err)
			}
			flowWalkBenchmarkHit, flowWalkBenchmarkMatch = hit, match
		}
	})
	b.Run("evaluation", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			hit, match, evaluation, err := m.evaluateFlowPacket(1, [512]byte{}, packet, now)
			if err != nil {
				b.Fatal(err)
			}
			flowWalkBenchmarkHit, flowWalkBenchmarkMatch, flowWalkBenchmarkEvaluation = hit, match, evaluation
		}
	})
}

func TestFlowWalkEffectsModes(t *testing.T) {
	for _, transmit := range []bool{false, true} {
		m, entry := allocationWalkModel()
		entry.meter = &meterAction{id: 1, register: 0}
		entry.counter = 1
		counter := &flowCounter{}
		m.flowCounters = map[uint32]*flowCounter{1: counter}
		m.meters = map[uint32]*meterObject{1: {}} // Disabled meter produces green (2).
		var input [512]byte
		input[239] = 0xa7
		frame := make([]byte, 64)
		var evaluation *flowEvaluation
		if transmit {
			m.txRoot = 1
			_, e, keep, err := m.steerTransmitRegisters(frame, input, 0, 0, 0)
			if err != nil || !keep {
				t.Fatalf("transmit: keep=%t err=%v", keep, err)
			}
			evaluation = e
			if e.metadata[31] != 0xa7 {
				t.Fatalf("TX applied meter: metadata=%x", e.metadata)
			}
		} else {
			hit, match, e, err := m.evaluateFlowPacket(1, input, &flowPacket{frame: frame}, time.Unix(1, 0))
			if err != nil || hit != entry {
				t.Fatalf("evaluation: hit=%p err=%v", hit, err)
			}
			evaluation = e
			if match[239] != 0xa6 {
				t.Fatalf("meter color/mask: got %x, want a6", match[239])
			}
		}
		if counter.packets != 0 || evaluation.firstCounter != counter || len(evaluation.counters) != 0 {
			t.Fatal("counter not staged exactly once")
		}
		evaluation.commit()
		if counter.packets != 1 || counter.octets != 64 {
			t.Fatalf("counter commit: %+v", counter)
		}
	}
}
