// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"bytes"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

func TestHostAndUplinkFunctionZeroRemainIsolated(t *testing.T) {
	raw := &peers{members: []device.PeerInfo{{ID: "h", Port: "host"}, {ID: "s", Port: "server"}, {ID: "x", Port: "unknown"}}, result: device.SendQueued}
	f := NewFunctions(raw)
	uplink, err := f.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	host, err := f.OpenPeer(1, 0, "host")
	if err != nil {
		t.Fatal(err)
	}
	vf, err := f.OpenPeer(2, 1, "host")
	if err != nil {
		t.Fatal(err)
	}
	a, b, c := bytes.Repeat([]byte{1}, 60), bytes.Repeat([]byte{2}, 60), bytes.Repeat([]byte{3}, 60)
	raw.rx = []device.Message{{From: "h", Data: encode(0, b)}, {From: "h", Data: encode(1, c)}, {From: "x", Data: encode(0, c)}, {From: "s", Data: encode(0, a)}}
	for _, test := range []struct {
		client *Client
		want   []byte
	}{{uplink, a}, {host, b}, {vf, c}} {
		got, ok := test.client.TryReceive()
		if !ok || !bytes.Equal(got, test.want) {
			t.Fatal("remote role/function isolation failed")
		}
		if _, ok := test.client.TryReceive(); ok {
			t.Fatal("duplicate or unauthorized frame")
		}
	}
	if !host.TryTransmit(b) || !vf.TryTransmit(c) || !uplink.TryTransmit(a) {
		t.Fatal("transmit blocked")
	}
	if raw.tx[0].From != "h" || raw.tx[1].From != "h" || raw.tx[2].From != "s" {
		t.Fatal("wrong remote role")
	}
	if _, err := f.OpenPeer(3, 0, "host"); err == nil {
		t.Fatal("duplicate remote endpoint")
	}
}

func TestConcurrentRemoteRolesPreservePartialFrames(t *testing.T) {
	raw := &limitedPeers{peers: peers{members: []device.PeerInfo{{ID: "h", Port: "host"}, {ID: "s", Port: "server"}}, result: device.SendQueued}, budget: 1}
	f := NewFunctions(raw)
	host, err := f.OpenPeer(1, 0, "host")
	if err != nil {
		t.Fatal(err)
	}
	uplink, err := f.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	frame := bytes.Repeat([]byte{7}, 9238)
	if host.TryTransmit(frame) {
		t.Fatal("partial frame completed")
	}
	raw.budget = 8
	if uplink.TryTransmit(make([]byte, 60)) {
		t.Fatal("uplink interrupted the host's frame")
	}
	uplink.Close()
	if !host.TryTransmit(frame) {
		t.Fatal("closing a different role discarded partial host frame")
	}
	if len(raw.tx) != 3 {
		t.Fatalf("partial frame restarted or lost: fragments=%d", len(raw.tx))
	}
}

func TestHostStateChannelDoesNotConsumePacketsOrConfiguration(t *testing.T) {
	hostState := append([]byte("MLX5HST1"), make([]byte, 8)...)
	config := append([]byte("MLX5CFG3"), make([]byte, 88)...)
	raw := &peers{rx: []device.Message{{From: "h", Data: hostState}, {From: "s", Data: config}, {From: "h", Data: encode(1, make([]byte, 60))}}}
	router := NewRouter(raw)
	if _, ok := router.Control().TryReceive(); ok {
		t.Fatal("control consumed another channel")
	}
	for _, channel := range []device.Peers{router.HostFunctions(), router.Configuration(), router.Packets()} {
		if _, ok := channel.TryReceive(); !ok {
			t.Fatal("channel lost its frame")
		}
	}
}
