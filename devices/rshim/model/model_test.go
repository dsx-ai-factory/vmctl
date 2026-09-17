// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "testing"

type peer struct {
	connected bool
	inbox     [][]byte
	remote    *peer
}

func (p *peer) Connected() bool { return p.connected }
func (p *peer) Pending() int    { return len(p.inbox) }
func (p *peer) TrySend(data []byte) bool {
	if !p.connected || len(p.remote.inbox) == 2 {
		return false
	}
	p.remote.inbox = append(p.remote.inbox, append([]byte(nil), data...))
	return true
}
func (p *peer) TryReceive() ([]byte, bool) {
	if len(p.inbox) == 0 {
		return nil, false
	}
	data := p.inbox[0]
	p.inbox = p.inbox[1:]
	return data, true
}

func TestFIFOInterruptResetAndBackpressure(t *testing.T) {
	a, b := &peer{connected: true}, &peer{connected: true}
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
	if host.Read(Status, 8)&StatusInvalid == 0 || b.Pending() != 0 {
		t.Fatal("partial FIFO write mutated peer")
	}
	a.connected = false
	host.Write(TX, 12, 8)
	if host.Read(Status, 8)&StatusConnected != 0 || host.Read(Status, 8)&StatusOverflow == 0 {
		t.Fatal("offline write was not reported")
	}
}
