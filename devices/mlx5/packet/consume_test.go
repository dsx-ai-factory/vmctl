// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"bytes"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

type consumingWirePeer struct{ data []byte }

func (*consumingWirePeer) List() []device.PeerInfo {
	return []device.PeerInfo{{ID: "server", Port: "server", Connected: true}}
}
func (*consumingWirePeer) TrySend(device.PeerID, []byte) device.SendResult {
	panic("consuming path fell back to copying")
}
func (p *consumingWirePeer) SendConsume(_ device.PeerID, data []byte) device.SendResult {
	p.data = data
	return device.SendQueued
}
func (p *consumingWirePeer) TryReceive() (device.Message, bool) {
	if p.data == nil {
		return device.Message{}, false
	}
	data := p.data
	p.data = nil
	return device.Message{From: "server", Data: data}, true
}

func TestClientConsumePreservesFramingAndTransfersBacking(t *testing.T) {
	for _, routed := range []bool{false, true} {
		peer := &consumingWirePeer{}
		var peers device.Peers = NewRouter(peer).Packets()
		if routed {
			peers = functionPeers{owner: &Functions{peers: peer}, function: 5}
		}
		c := NewClient(peers, 5)
		frame := device.AcquirePacket(1514)
		for i := range frame {
			frame[i] = byte(i)
		}
		want := bytes.Clone(frame)
		address := &frame[0]
		capacity := cap(frame)
		if c.TransmitConsume(frame) != device.SendQueued {
			t.Fatal("send failed")
		}
		if &peer.data[0] != address {
			t.Fatal("wire adapter copied instead of moving owned frame")
		}
		function, decoded, ok := decode(peer.data)
		if !ok || function != 5 || !bytes.Equal(decoded, want) {
			t.Fatal("wire format changed")
		}
		// For the function-routing variant receive directly, because routing requires
		// separately registered function state; the consumer forwarding is tested above.
		if routed {
			device.ReleasePacketConsume(peer.data)
			continue
		}
		got, ok := c.TryReceive()
		if !ok || !bytes.Equal(got, want) || &got[0] != address || cap(got) != capacity {
			t.Fatal("receive lost bytes, ownership, or reusable capacity")
		}
		device.ReleasePacketConsume(got)
	}
}
