// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"

	"github.com/nvidia-dev/vmctl/pkg/device"
)

type peer struct {
	id        device.PeerID
	port      string
	connected bool
	inbox     []device.Message
	remote    *peer
}

func (p *peer) List() []device.PeerInfo {
	return []device.PeerInfo{{ID: p.remote.id, Port: p.remote.port, Connected: p.connected}}
}
func (p *peer) TrySend(to device.PeerID, data []byte) device.SendResult {
	if to != p.remote.id {
		return device.SendUnauthorized
	}
	if !p.connected {
		return device.SendDisconnected
	}
	if len(p.remote.inbox) == 2 {
		return device.SendFull
	}
	p.remote.inbox = append(p.remote.inbox, device.Message{From: p.id, Data: append([]byte(nil), data...)})
	return device.SendQueued
}
func (p *peer) TryReceive() (device.Message, bool) {
	if len(p.inbox) == 0 {
		return device.Message{}, false
	}
	data := p.inbox[0]
	p.inbox = p.inbox[1:]
	return data, true
}

func TestFIFOInterruptResetAndBackpressure(t *testing.T) {
	a, b := &peer{id: "host-id", port: "host", connected: true}, &peer{id: "bmc-id", port: "bmc", connected: true}
	a.remote = b
	b.remote = a
	host, err := New("host", a)
	if err != nil {
		t.Fatal(err)
	}
	bmc, err := New("bmc", b)
	if err != nil {
		t.Fatal(err)
	}
	bmc.Write(InterruptEnable, 1, 8)
	for _, word := range []uint64{0x8877665544332211, 0xffeeddccbbaa9988, 42} {
		host.Write(TX, word, 8)
	}
	if host.Read(Status, 8)&StatusOverflow == 0 {
		t.Fatal("full FIFO did not set overflow")
	}
	if !bmc.IRQ() {
		t.Fatal("receive interrupt missing")
	}
	if got := bmc.Read(RX, 8); got != 0x8877665544332211 {
		t.Fatalf("first word %x", got)
	}
	if got := bmc.Read(RX, 8); got != 0xffeeddccbbaa9988 {
		t.Fatalf("second word %x", got)
	}
	if bmc.IRQ() {
		t.Fatal("interrupt did not clear after drain")
	}
	bmc.Write(TX, 0x1122334455667788, 8)
	if got := host.Read(RX, 8); got != 0x1122334455667788 {
		t.Fatalf("reverse direction %x", got)
	}
	host.Write(Scratch, 77, 8)
	host.Reset()
	if host.Read(Scratch, 8) != 0 || host.Read(Status, 8) != StatusConnected {
		t.Fatal("reset did not clear local state")
	}
	host.Write(TX, 12, 4)
	if host.Read(Status, 8)&StatusInvalid == 0 || len(b.inbox) != 0 {
		t.Fatal("partial FIFO write mutated peer")
	}
	a.connected = false
	host.Write(TX, 12, 8)
	if host.Read(Status, 8)&StatusConnected != 0 || host.Read(Status, 8)&StatusOverflow == 0 {
		t.Fatal("offline write was not reported")
	}
}

func TestRShimRejectsWrongSenderAndBoundsReceiveFIFO(t *testing.T) {
	a, b := &peer{id: "host-id", port: "host", connected: true}, &peer{id: "bmc-id", port: "bmc", connected: true}
	a.remote, b.remote = b, a
	host, err := New("host", a)
	if err != nil {
		t.Fatal(err)
	}
	a.inbox = append(a.inbox, device.Message{From: "other", Data: make([]byte, 8)}, device.Message{From: b.id, Data: []byte{1}})
	for i := range FIFOSize + 1 {
		data := make([]byte, 8)
		binary.LittleEndian.PutUint64(data, uint64(i))
		a.inbox = append(a.inbox, device.Message{From: b.id, Data: data})
	}
	host.IRQ()
	status := host.Read(Status, 8)
	if status&StatusInvalid == 0 || status>>32 != FIFOSize || len(a.inbox) != 1 {
		t.Fatalf("status=%x remaining=%d", status, len(a.inbox))
	}
	for i := range FIFOSize + 1 {
		if got := host.Read(RX, 8); got != uint64(i) {
			t.Fatalf("word %d=%d", i, got)
		}
	}
	a.inbox = append(a.inbox, device.Message{From: b.id, Data: make([]byte, 8)})
	host.IRQ()
	host.Reset()
	if status := host.Read(Status, 8); status != StatusConnected || len(a.inbox) != 0 {
		t.Fatalf("reset status=%x", status)
	}
}

func TestRShimRequiresComplementaryPeer(t *testing.T) {
	a, b := &peer{id: "host-id", port: "host"}, &peer{id: "other-host", port: "host"}
	a.remote, b.remote = b, a
	_, err := New("host", a)
	if err == nil || err.Error() != "RShim requires one bmc peer" {
		t.Fatalf("error=%v", err)
	}
}
