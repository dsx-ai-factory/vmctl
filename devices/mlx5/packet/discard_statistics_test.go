// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

func TestRejectedAndFlushedFramesAreCounted(t *testing.T) {
	raw := &peers{members: []device.PeerInfo{{ID: "s", Port: "server"}}}
	c := &statistics.Collection{}
	f := NewFunctions(raw)
	f.SetStatistics(c)
	p, err := f.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	v, err := f.Open(1)
	if err != nil {
		t.Fatal(err)
	}
	defer v.Close()
	defer p.Close()
	raw.rx = []device.Message{{From: "s", Data: []byte{1}}, {From: "foreign", Data: encode(0, make([]byte, 60))}, {From: "s", Data: encode(2, make([]byte, 60))}, {From: "s", Data: encode(1, make([]byte, 60))}}
	p.TryReceive()
	got := c.Snapshot()["transport/rejected"]
	for _, k := range []string{"rx_malformed_drops", "rx_wrong_peer_drops", "rx_unrouted_drops"} {
		if got[k] != 1 {
			t.Fatalf("%s: %v", k, got)
		}
	}
	f.Reset()
	if c.Snapshot()["transport/1"]["reset_drops"] != 1 {
		t.Fatal(c.Snapshot())
	}
	raw.rx = []device.Message{{From: "s", Data: encode(1, make([]byte, 60))}}
	p.TryReceive()
	v.Discard()
	if c.Snapshot()["transport/1"]["discard_drops"] != 1 {
		t.Fatal(c.Snapshot())
	}
}
