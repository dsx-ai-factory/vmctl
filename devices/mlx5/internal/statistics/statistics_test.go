// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package statistics

import (
	"sync"
	"testing"
)

func TestConcurrentSnapshotsAndLifetimePeak(t *testing.T) {
	c := &Collection{}
	var workers sync.WaitGroup
	for range 4 {
		workers.Go(func() {
			counter := c.Group("pf")
			for n := 1; n <= 128; n++ {
				counter.Add(RXNoBuffer, 1)
				counter.Queue(uint64(n))
				c.Snapshot()
			}
		})
	}
	workers.Wait()
	c.Group("pf").Queue(0)
	got := c.Snapshot()["pf"]
	if got["rx_no_buffer_drops"] != 512 || got["queue_peak"] != 128 || got["queue_depth"] != 0 {
		t.Fatalf("snapshot: %v", got)
	}
	var disabled *Collection
	disabled.Group("pf").Add(TXPackets, 1)
	disabled.Group("pf").Queue(128)
	if len(disabled.Snapshot()) != 0 {
		t.Fatal("disabled counters allocated groups")
	}
}
