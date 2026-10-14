// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "testing"

type allocationForwardLink struct{ sent int }

func (l *allocationForwardLink) TryTransmit([]byte) bool  { l.sent++; return true }
func (*allocationForwardLink) TryReceive() ([]byte, bool) { return nil, false }

func allocationForwardModel() (*Model, *allocationForwardLink) {
	m, hit := allocationWalkModel()
	m.fdbRoot = 1
	hit.destination = 0xffff
	l := &allocationForwardLink{}
	m.link = l
	m.port.admin = 1
	m.port.vportAdmin = 1
	m.port.eswAdmin = 1
	return m, l
}
func TestForwardUneditedAllocation(t *testing.T) {
	m, link := allocationForwardModel()
	packet := switchPacket{source: 0xffff, frame: ethernetFrame()}
	n := testing.AllocsPerRun(1000, func() {
		sent := link.sent
		consumed, err := m.forwardSwitchPacket(&packet)
		if err != nil || !consumed || link.sent != sent+1 {
			t.Fatalf("forward: consumed=%t sent=%d err=%v", consumed, link.sent-sent, err)
		}
	})
	if n != 0 {
		t.Fatalf("unedited forwarding: %g allocations", n)
	}
}
func BenchmarkForwardUnedited(b *testing.B) {
	m, _ := allocationForwardModel()
	packet := switchPacket{source: 0xffff, frame: ethernetFrame()}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if _, err := m.forwardSwitchPacket(&packet); err != nil {
			b.Fatal(err)
		}
	}
}

func TestForwardCountedAllocation(t *testing.T) {
	m, link := allocationForwardModel()
	counter := &flowCounter{}
	m.tables[1].entries[0].counter = 1
	m.flowCounters = map[uint32]*flowCounter{1: counter}
	packet := switchPacket{source: 0xffff, frame: ethernetFrame()}
	n := testing.AllocsPerRun(1000, func() {
		before := counter.packets
		consumed, err := m.forwardSwitchPacket(&packet)
		if err != nil || !consumed || counter.packets != before+1 {
			t.Fatalf("counted forwarding: consumed=%t err=%v", consumed, err)
		}
	})
	if counter.packets != uint64(link.sent) || counter.octets != uint64(link.sent*len(packet.frame)) {
		t.Fatal("counter commit diverged from delivery")
	}
	if n != 0 {
		t.Fatalf("counted forwarding: %g allocations", n)
	}
}

func TestForwardRepeatedCounters(t *testing.T) {
	m, link := allocationForwardModel()
	second, _ := allocationWalkModel()
	third, _ := allocationWalkModel()
	m.tables[2] = second.tables[1]
	m.tables[3] = third.tables[1]
	m.tables[1].entries[0].kind = 1
	m.tables[1].entries[0].destination = 2
	m.tables[2].entries[0].kind = 1
	m.tables[2].entries[0].destination = 3
	m.tables[3].entries[0].destination = 0xffff
	m.tables[1].entries[0].counter = 1
	m.tables[2].entries[0].counter = 2
	m.tables[3].entries[0].counter = 1
	a, b := &flowCounter{}, &flowCounter{}
	m.flowCounters = map[uint32]*flowCounter{1: a, 2: b}
	packet := switchPacket{source: 0xffff, frame: ethernetFrame()}
	if ok, err := m.forwardSwitchPacket(&packet); err != nil || !ok {
		t.Fatalf("forward: %t %v", ok, err)
	}
	if link.sent != 1 || a.packets != 2 || b.packets != 1 || a.octets != uint64(2*len(packet.frame)) || b.octets != uint64(len(packet.frame)) {
		t.Fatalf("counter visits: sends=%d a=%+v b=%+v", link.sent, a, b)
	}
}
