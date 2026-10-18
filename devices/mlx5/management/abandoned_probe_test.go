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

// A killed MFT caller cannot release its ICMD semaphore. Later probes must
// recover without a device reset, including when the old reply arrives late.
func TestAbandonedModeProbeRecovers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		network := &bus{queues: make(map[device.PeerID][]device.Message)}
		g := management.NewGateway(endpoint{network, "dpu"})
		submit(t, g, 0x9034, 1, make([]byte, 16))
		old, valid := management.Decode(network.queues["server"][0].Data)
		if !valid {
			t.Fatal("invalid original request")
		}
		// The caller is killed without polling completion or releasing its lock.
		time.Sleep(30 * time.Second)
		write(t, g, 10, 0, 456)
		if owner := transfer(t, g, 10, 0, nil); owner != 456 {
			t.Fatalf("abandoned ICMD owner blocks next probe: got %d, want 456", owner)
		}
		// Release the new owner's lock so the normal query helper can acquire it.
		write(t, g, 10, 0, 0)
		submit(t, g, 0x9034, 1, make([]byte, 16))
		old.SetReply()
		network.queues["dpu"] = append(network.queues["dpu"], device.Message{From: "server", Data: old[:]})
		if transfer(t, g, 1, 0, nil)&1 == 0 {
			t.Fatal("late response completed new query")
		}
		current, valid := management.Decode(network.queues["server"][1].Data)
		if !valid {
			t.Fatal("invalid new request")
		}
		current.SetReply()
		current[24+6] |= 0x80
		network.queues["dpu"] = append(network.queues["dpu"], device.Message{From: "server", Data: current[:]})
		if _, status := receive(t, g, 16); status != 0 {
			t.Fatalf("new query failed: %d", status)
		}
	})
}

func TestActiveModeProbeRetainsOwnership(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := management.NewGateway(nil)
		write(t, g, 10, 0, 123)
		for range 10 {
			time.Sleep(3 * time.Second)
			// Mailbox writes are owner activity; a competing lock attempt is not.
			write(t, g, 1, 0x100000, 0x08040000)
			write(t, g, 10, 0, 456)
			if owner := transfer(t, g, 10, 0, nil); owner != 123 {
				t.Fatalf("active owner stolen: %d", owner)
			}
		}
		// Contending probes must not keep an abandoned owner's lease alive.
		for range 10 {
			time.Sleep(3 * time.Second)
			_ = transfer(t, g, 10, 0, nil)
		}
		write(t, g, 10, 0, 456)
		if owner := transfer(t, g, 10, 0, nil); owner != 456 {
			t.Fatalf("contender polling prevented recovery: %d", owner)
		}
	})
}
