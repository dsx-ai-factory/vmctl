// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"encoding/binary"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

// overflowMessages is enough to fill a queue to limits.SoftwareQueueDepth and
// leave 2 further messages to demultiplex past that point.
const overflowMessages = limits.SoftwareQueueDepth + 2

func TestRouterControlOverflowRemainsLossless(t *testing.T) {
	raw := &peers{}
	for i := range overflowMessages {
		data := make([]byte, 4)
		binary.BigEndian.PutUint32(data, uint32(i))
		raw.rx = append(raw.rx, device.Message{From: "server", Data: data})
	}
	c := &statistics.Collection{}
	router := NewRouter(raw)
	router.SetStatistics(c)
	for range overflowMessages/64 + 1 {
		router.Packets().TryReceive()
	}
	for i := range overflowMessages {
		message, ok := router.Control().TryReceive()
		if !ok || len(message.Data) != 4 || binary.BigEndian.Uint32(message.Data) != uint32(i) {
			t.Fatalf("control message %d lost or reordered", i)
		}
	}
	if got := c.Snapshot()["router/control"]; got["queue_full_drops"] != 0 || got["queue_depth"] != 0 {
		t.Fatalf("control overflow: %v", got)
	}
}

func TestRouterStatisticsCountsPacketOverflowDrops(t *testing.T) {
	raw := &peers{}
	for range overflowMessages {
		raw.rx = append(raw.rx, device.Message{From: "server", Data: encode(0, make([]byte, 60))})
	}
	c := &statistics.Collection{}
	router := NewRouter(raw)
	router.SetStatistics(c)
	for range overflowMessages/64 + 1 {
		router.Control().TryReceive()
	}
	got := c.Snapshot()["router/packets"]
	if got["queue_full_drops"] != 2 || got["queue_depth"] != limits.SoftwareQueueDepth || got["queue_peak"] != limits.SoftwareQueueDepth {
		t.Fatalf("overflow: %v", got)
	}
	for range limits.SoftwareQueueDepth {
		if _, ok := router.Packets().TryReceive(); !ok {
			t.Fatal("lost a retained packet")
		}
	}
	got = c.Snapshot()["router/packets"]
	if got["queue_depth"] != 0 || got["queue_full_drops"] != 2 {
		t.Fatalf("drain: %v", got)
	}
}

func TestFunctionStatisticsCountsOverflowDrops(t *testing.T) {
	raw := &peers{members: []device.PeerInfo{{ID: "server", Port: "server"}}}
	for range overflowMessages {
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
	for range overflowMessages/64 + 1 {
		pf.TryReceive()
	}
	got := c.Snapshot()["transport/1"]
	if got["queue_full_drops"] != 2 || got["queue_depth"] != limits.SoftwareQueueDepth {
		t.Fatalf("overflow: %v", got)
	}
	for range limits.SoftwareQueueDepth {
		if _, ok := vf.TryReceive(); !ok {
			t.Fatal("lost a retained packet")
		}
	}
	got = c.Snapshot()["transport/1"]
	if got["queue_depth"] != 0 || got["queue_full_drops"] != 2 {
		t.Fatalf("drain: %v", got)
	}
	f.Reset()
	got = c.Snapshot()["transport/1"]
	if got["queue_depth"] != 0 || got["queue_peak"] != limits.SoftwareQueueDepth || got["queue_full_drops"] != 2 {
		t.Fatalf("reset: %v", got)
	}
}
