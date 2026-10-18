// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package management_test

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/management"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
	"testing/synctest"
	"time"
)

// Diagnostic experiment: a caller disappears without releasing its ICMD lock.
func TestDiagnosticAbandonedModeProbe(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		network := &bus{queues: make(map[device.PeerID][]device.Message)}
		g := management.NewGateway(endpoint{network, "dpu"})
		submit(t, g, 0x9034, 1, make([]byte, 16))
		time.Sleep(5 * time.Second)
		status := transfer(t, g, 1, 0, nil)
		if status&0xffff != 6<<8 {
			t.Fatalf("missing response status: %#x", status)
		}
		for range 3 {
			time.Sleep(30 * time.Second)
			write(t, g, 10, 0, 456)
			if owner := transfer(t, g, 10, 0, nil); owner != 123 {
				t.Fatalf("unexpected owner: %d", owner)
			}
		}
		t.Log("Reproduced: timed-out command retains abandoned ICMD owner across three subsequent 30-second probes")
		write(t, g, 10, 0, 0)
		write(t, g, 10, 0, 456)
		if owner := transfer(t, g, 10, 0, nil); owner != 456 {
			t.Fatalf("explicit release did not permit recovery: %d", owner)
		}
	})
}
