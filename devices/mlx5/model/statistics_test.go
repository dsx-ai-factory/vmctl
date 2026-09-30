// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
)

func TestReceiveStatisticsDistinguishBufferAndCompletionDrops(t *testing.T) {
	m, mem, _ := packetFixture(t)
	c := &statistics.Collection{}
	m.SetStatistics(c)
	rq := m.objects[resourceKey{0x908, 1}]
	frame := ethernetFrame()
	// No posted WQE and a full CQ are retryable: the switch may hold the
	// frame instead of treating it as delivered. An invalid producer is a
	// guest-driver fault that retrying cannot fix, so it still consumes.
	for _, step := range []struct {
		producer uint32
		consumed bool
	}{{0, false}, {5, true}, {1, false}} {
		binary.BigEndian.PutUint32(mem.data[0x30018:], step.producer)
		m.cqs[2].producer = 4
		consumed, err := m.receive(rq, frame, 0)
		if err != nil {
			t.Fatal(err)
		}
		if consumed != step.consumed {
			t.Fatalf("producer=%d: consumed=%v, want %v", step.producer, consumed, step.consumed)
		}
	}
	m.cqs[2].producer = 0
	wqe := mem.data[0x51000:0x51010]
	binary.BigEndian.PutUint32(wqe, 64)
	binary.BigEndian.PutUint32(wqe[4:], 0x144)
	binary.BigEndian.PutUint64(wqe[8:], 0x61000)
	if consumed, err := m.receive(rq, frame, 0); err != nil {
		t.Fatal(err)
	} else if !consumed {
		t.Fatal("successful receive must report consumed")
	}
	got := c.Snapshot()["pf"]
	for name, want := range map[string]uint64{"rx_no_buffer_drops": 1, "rx_invalid_producer_drops": 1, "rx_completion_full_drops": 1, "rx_packets": 1, "rx_bytes": 60} {
		if got[name] != want {
			t.Fatalf("%s=%d, want %d; snapshot=%v", name, got[name], want, got)
		}
	}
	if rq.consumer != 1 {
		t.Fatalf("dropped frames consumed receive buffers: %d", rq.consumer)
	}
}

func TestSwitchStatisticsSeparateIngressLossFromBackpressure(t *testing.T) {
	m, _, link := packetFixture(t)
	c := &statistics.Collection{}
	m.SetStatistics(c)
	m.sfSupported = true
	table, group := switchTestTable(t, m, 4)
	switchTestRule(t, m, table, group, 0, 0, 0, 0, 0xffff)
	link.blocked = true
	for range limits.SoftwareQueueDepth {
		if !m.enqueueSwitch(0, 0, ethernetFrame()) {
			t.Fatal("queue filled early")
		}
	}
	// Check ingress rejection in isolation, via the external-link work item
	// directly instead of HandleEvents: HandleEvents also runs workSwitch in
	// the same pass, which would start draining the just-filled queue (drops
	// are prompt now, not held) before this assertion ever saw it genuinely
	// full.
	link.rx = append(link.rx, ethernetFrame())
	if _, err := (packetWork{model: m, kind: workReceive}).run(); err != nil {
		t.Fatal(err)
	}
	got := c.Snapshot()["pf"]
	if got["switch_ingress_full_drops"] != 1 || got["queue_full_rejections"] != 1 {
		t.Fatalf("full switch snapshot: %v", got)
	}
	// Every already-admitted frame gets its own delivery attempt and drains
	// on it instead of blocking the queue: the destination stays
	// unavailable throughout, so each one is dropped and counted, never
	// held. Keep calling HandleEvents until the backlog is gone instead of
	// assuming one call's budget covers the whole queue.
	for got["queue_depth"] != 0 {
		if err := m.HandleEvents(); err != nil {
			t.Fatal(err)
		}
		got = c.Snapshot()["pf"]
	}
	if got["queue_full_drops"] != limits.SoftwareQueueDepth || got["queue_peak"] != limits.SoftwareQueueDepth {
		t.Fatalf("drained switch snapshot: %v", got)
	}
	m.Reset()
	got = c.Snapshot()["pf"]
	if got["queue_depth"] != 0 || got["queue_peak"] != limits.SoftwareQueueDepth || got["switch_ingress_full_drops"] != 1 || got["resets"] != 1 {
		t.Fatalf("reset lost lifetime counters: %v", got)
	}
}

func TestChildStatisticsStaySeparateAcrossSFReuse(t *testing.T) {
	m, _ := sfManager(t)
	c := &statistics.Collection{}
	m.SetStatistics(c)
	for range 2 {
		mustCommand(t, m, opAllocSF, sfRequest(SFBaseID, 16))
		m.sfs[0].model.stats.Add(statistics.RXNoBuffer, 1)
		mustCommand(t, m, opDeallocSF, sfRequest(SFBaseID, 16))
	}
	got := c.Snapshot()
	if got["pf"]["rx_no_buffer_drops"] != 0 || got["sf/32768"]["rx_no_buffer_drops"] != 2 {
		t.Fatalf("SF counters crossed functions or disappeared on reuse: %v", got)
	}
}
