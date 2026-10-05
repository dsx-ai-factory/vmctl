// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package statistics

import "testing"

func TestBlockedIntervalDoesNotCountRetriesTwice(t *testing.T) {
	c := &Collection{}
	s := c.Group("transport/0")
	s.Capacity(1024)
	s.blockedAt(true, 100)
	s.blockedAt(true, 150)
	s.blockedAt(false, 200)
	s.blockedAt(false, 250)
	got := c.Snapshot()["transport/0"]
	if got["blocked_ns"] != 100 || got["blocked"] != 0 || got["queue_capacity"] != 1024 {
		t.Fatal(got)
	}
	s.blockedAt(true, 300)
	s.blockedAt(false, 350)
	if c.Snapshot()["transport/0"]["blocked_ns"] != 150 {
		t.Fatal(c.Snapshot())
	}
}
