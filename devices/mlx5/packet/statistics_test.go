// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

func TestRouterStatisticsCountOverflowWithoutCountingQueuedFrames(t *testing.T) {
	raw := &peers{}
	for range 130 {
		raw.rx = append(raw.rx, device.Message{From: "server", Data: encode(0, make([]byte, 60))})
	}
	c := &statistics.Collection{}
	router := NewRouter(raw)
	router.SetStatistics(c)
	for range 3 {
		router.Control().TryReceive()
	}
	got := c.Snapshot()["router/packets"]
	if got["queue_full_drops"] != 2 || got["queue_depth"] != 128 || got["queue_peak"] != 128 {
		t.Fatalf("overflow: %v", got)
	}
	for range 128 {
		if _, ok := router.Packets().TryReceive(); !ok {
			t.Fatal("overflow lost a previously queued packet")
		}
	}
	got = c.Snapshot()["router/packets"]
	if got["queue_depth"] != 0 || got["queue_full_drops"] != 2 {
		t.Fatalf("drain: %v", got)
	}
}

func TestFunctionStatisticsCountOverflowAndResetDepth(t *testing.T) {
	raw := &peers{members: []device.PeerInfo{{ID: "server", Port: "server"}}}
	for range 130 {
		raw.rx = append(raw.rx, device.Message{From: "server", Data: encode(1, make([]byte, 60))})
	}
	c := &statistics.Collection{}
	f := NewFunctions(raw)
	f.SetStatistics(c)
	pf, err := f.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	vf, err := f.Open(1)
	if err != nil {
		t.Fatal(err)
	}
	defer pf.Close()
	defer vf.Close()
	for range 3 {
		pf.TryReceive()
	}
	got := c.Snapshot()["transport/1"]
	if got["queue_full_drops"] != 2 || got["queue_depth"] != 128 {
		t.Fatalf("overflow: %v", got)
	}
	f.Reset()
	got = c.Snapshot()["transport/1"]
	if got["queue_depth"] != 0 || got["queue_peak"] != 128 || got["queue_full_drops"] != 2 {
		t.Fatalf("reset: %v", got)
	}
}
