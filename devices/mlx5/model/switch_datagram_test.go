// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/packet"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type switchFragmentPeers struct {
	budget int
	sent   [][]byte
}

func (p *switchFragmentPeers) List() []device.PeerInfo {
	return []device.PeerInfo{{ID: "server", Port: "server"}}
}
func (p *switchFragmentPeers) TryReceive() (device.Message, bool) { return device.Message{}, false }
func (p *switchFragmentPeers) TrySend(_ device.PeerID, data []byte) device.SendResult {
	if p.budget == 0 {
		return device.SendFull
	}
	p.budget--
	p.sent = append(p.sent, bytes.Clone(data))
	return device.SendQueued
}

// A full peer queue drops a whole frame and permits later frames to progress.
func TestSwitchRecoversAfterJumboQueueFull(t *testing.T) {
	m, _, _ := packetFixture(t)
	m.sfSupported = true
	fdb, group := switchTestTable(t, m, 4)
	switchTestRule(t, m, fdb, group, 0, 0, 9, 0, 0xffff)
	peers := &switchFragmentPeers{budget: 0}
	m.SetPacketLink(packet.NewClient(peers, 0))
	a := bytes.Repeat([]byte{0x41}, 9000)
	copy(a, ethernetFrame())
	if consumed, err := m.forwardSwitch(switchPacket{source: 0, sqn: 9, frame: a}); err != nil || !consumed {
		t.Fatalf("first packet: consumed=%v err=%v", consumed, err)
	}
	if len(peers.sent) != 0 {
		t.Fatalf("expected no partial transmission, got %d", len(peers.sent))
	}
	peers.budget = 100
	// The switch consumed (dropped) A. Subsequent packets are new frames, never
	// retries of A. Ample transport capacity must permit them to make progress.
	for i := 0; i < 3; i++ {
		b := bytes.Repeat([]byte{byte(0x42 + i)}, 9000)
		copy(b, ethernetFrame())
		if consumed, err := m.forwardSwitch(switchPacket{source: 0, sqn: 9, frame: b}); err != nil || !consumed {
			t.Fatalf("later packet: consumed=%v err=%v", consumed, err)
		}
	}
	if len(peers.sent) != 3 {
		t.Fatal("expected three atomic jumbo datagrams after transport capacity recovered")
	}
}
