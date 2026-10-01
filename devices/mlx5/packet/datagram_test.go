// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"bytes"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

type limitedPeers struct {
	peers
	budget int
}

func (p *limitedPeers) TrySend(to device.PeerID, data []byte) device.SendResult {
	if p.budget == 0 {
		return device.SendFull
	}
	p.budget--
	return p.peers.TrySend(to, data)
}

func TestJumboDatagramsAreAtomicAcrossFunctionsAndRoles(t *testing.T) {
	raw := &limitedPeers{peers: peers{members: []device.PeerInfo{{ID: "s", Port: "server"}, {ID: "h", Port: "host"}}, result: device.SendQueued}, budget: 0}
	f := NewFunctions(raw)
	a, err := f.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.OpenPeer(1, 0, "host")
	if err != nil {
		t.Fatal(err)
	}
	frame := bytes.Repeat([]byte{1}, MaxFrame)
	if a.TryTransmit(frame) || len(raw.tx) != 0 {
		t.Fatal("full queue emitted a partial frame")
	}
	raw.budget = 2
	other := bytes.Repeat([]byte{2}, MaxFrame)
	if !b.TryTransmit(other) || !a.TryTransmit(frame) {
		t.Fatal("a failed send blocked another function or its own retry")
	}
	if len(raw.tx) != 2 {
		t.Fatalf("expected two datagrams, got %d", len(raw.tx))
	}
	for i, want := range [][]byte{other, frame} {
		if !bytes.Equal(raw.tx[i].Data, encode(0, want)) || len(raw.tx[i].Data) > device.MaxMessageSize {
			t.Fatal("datagram changed or exceeded transport limit")
		}
	}
	if raw.tx[0].From != "h" || raw.tx[1].From != "s" {
		t.Fatal("wrong destination role")
	}
	raw.rx = []device.Message{{From: "s", Data: raw.tx[1].Data}, {From: "h", Data: raw.tx[0].Data}}
	for _, tc := range []struct {
		client *Client
		want   []byte
	}{{a, frame}, {b, other}} {
		got, ok := tc.client.TryReceive()
		if !ok || !bytes.Equal(got, tc.want) {
			t.Fatal("jumbo datagram lost or corrupted")
		}
	}
}

func TestOversizedFrameDoesNotPoisonNextDatagram(t *testing.T) {
	raw := &peers{members: []device.PeerInfo{{ID: "s", Port: "server"}}, result: device.SendQueued}
	c := NewClient(raw, 0)
	if c.TryTransmit(make([]byte, MaxFrame+1)) || len(raw.tx) != 0 {
		t.Fatal("oversized frame was sent")
	}
	good := bytes.Repeat([]byte{3}, MaxFrame)
	if !c.TryTransmit(good) || len(raw.tx) != 1 {
		t.Fatal("valid jumbo blocked after oversized frame")
	}
	raw.rx = []device.Message{{From: "unknown", Data: encode(0, good)}, {From: "s", Data: append(encode(0, good), 0)}, {From: "s", Data: encode(0, good)}}
	got, ok := c.TryReceive()
	if !ok || !bytes.Equal(got, good) {
		t.Fatal("invalid or foreign datagram blocked valid frame")
	}
}
