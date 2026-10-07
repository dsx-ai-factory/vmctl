// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

func TestTransmitDropReasons(t *testing.T) {
	c := &statistics.Collection{}
	s := c.Group("pf")
	countTransmitDrop(s, device.SendDisconnected)
	countTransmitDrop(s, device.SendInvalid)
	got := c.Snapshot()["pf"]
	if got["queue_full_drops"] != 0 || got["tx_disconnected_drops"] != 1 || got["tx_invalid_drops"] != 1 {
		t.Fatal(got)
	}
	countTransmitDrop(s, device.SendFull)
	if c.Snapshot()["pf"]["queue_full_drops"] != 1 {
		t.Fatal(c.Snapshot())
	}
}
