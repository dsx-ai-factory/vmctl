// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

func TestTransmitPreservesAdmissionResult(t *testing.T) {
	p := &peers{members: []device.PeerInfo{{ID: "s", Port: "server"}}}
	c := NewClient(p, 0)
	for _, want := range []device.SendResult{device.SendQueued, device.SendFull, device.SendDisconnected, device.SendInvalid} {
		p.result = want
		if got := c.TransmitResult(make([]byte, 60)); got != want {
			t.Fatalf("got %v want %v", got, want)
		}
	}
	p.result = device.SendQueued
	if got := c.TransmitResult([]byte{1}); got != device.SendInvalid {
		t.Fatalf("invalid: %v", got)
	}
	c.Close()
	if got := c.TransmitResult(make([]byte, 60)); got != device.SendDisconnected {
		t.Fatalf("closed: %v", got)
	}
}
