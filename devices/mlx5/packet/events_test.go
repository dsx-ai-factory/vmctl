// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"bytes"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

func TestFinishingFragmentedFrameWakesOtherFunction(t *testing.T) {
	raw := &limitedPeers{peers: peers{members: []device.PeerInfo{{ID: "s", Port: "server"}}, result: device.SendQueued}, budget: 1}
	f := NewFunctions(raw)
	a, err := f.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	b, err := f.Open(1)
	if err != nil {
		t.Fatal(err)
	}
	n := &notificationCount{}
	f.SetNotifier(1, n)
	large := bytes.Repeat([]byte{1}, 9238)
	if a.TryTransmit(large) {
		t.Fatal("partial frame reported complete")
	}
	raw.budget = 8
	other := bytes.Repeat([]byte{2}, 9238)
	if b.TryTransmit(other) {
		t.Fatal("another function bypassed partial frame")
	}
	raw.budget = 8
	if !a.TryTransmit(large) {
		t.Fatal("fragment owner did not resume")
	}
	if n.calls != 1 {
		t.Fatalf("waiting function was not woken: %d", n.calls)
	}
	if !b.TryTransmit(other) {
		t.Fatal("waiting function could not resume")
	}
	for i := range raw.tx {
		raw.tx[i].From = "host"
	}
	receiver := framePeers(&peers{members: []device.PeerInfo{{ID: "host", Port: "host"}}, rx: raw.tx})
	for function, want := range [][]byte{large, other} {
		message, ok := receiver.TryReceive()
		if !ok || message.From != "host" || !bytes.Equal(message.Data, encode(uint16(function), want)) {
			t.Fatalf("concurrent function %d lost or corrupted its frame", function)
		}
	}
	if _, ok := receiver.TryReceive(); ok {
		t.Fatal("duplicate jumbo frame")
	}
}

type notificationCount struct{ calls int }

func (n *notificationCount) Notify() { n.calls++ }

func TestDiscardingFragmentOwnerWakesOtherFunction(t *testing.T) {
	for _, operation := range []string{"reset", "discard", "close"} {
		t.Run(operation, func(t *testing.T) {
			raw := &limitedPeers{peers: peers{members: []device.PeerInfo{{ID: "s", Port: "server"}}, result: device.SendQueued}, budget: 1}
			f := NewFunctions(raw)
			a, err := f.Open(0)
			if err != nil {
				t.Fatal(err)
			}
			b, err := f.Open(1)
			if err != nil {
				t.Fatal(err)
			}
			n := &notificationCount{}
			f.SetNotifier(1, n)
			if a.TryTransmit(bytes.Repeat([]byte{1}, 9238)) || b.TryTransmit(make([]byte, 60)) {
				t.Fatal("partial frame did not block both functions")
			}
			switch operation {
			case "reset":
				f.Reset()
			case "discard":
				f.Discard(0)
			case "close":
				a.Close()
			}
			if n.calls != 1 {
				t.Fatalf("waiting function wakeups=%d", n.calls)
			}
			raw.budget = 1
			if !b.TryTransmit(make([]byte, 60)) {
				t.Fatal("discarded frame still owns shared transport")
			}
		})
	}
}

func TestGenerationAckPreservesConcurrentInterrupt(t *testing.T) {
	b := NewBAR(&peers{})
	b.HandleEvents()
	sequence := b.Read(EventSequence, 8)
	b.HandleEvents() // A packet or committed configuration arrives during drain.
	b.Write(EventAck, sequence, 8)
	if !b.IRQ() {
		t.Fatal("acknowledgment lost concurrent arrival")
	}
	b.Write(EventAck, b.Read(EventSequence, 8), 8)
	if b.IRQ() {
		t.Fatal("acknowledged generation remained asserted")
	}
	b.Write(EventAck, 0, 8)
	if b.IRQ() {
		t.Fatal("stale acknowledgment reasserted the interrupt")
	}
	b.Reset()
	if !b.IRQ() {
		t.Fatal("reset did not request reconciliation")
	}
}

func TestDemultiplexedVFPacketWakesOnlyItsFrontend(t *testing.T) {
	raw := &peers{members: []device.PeerInfo{{ID: "s", Port: "server"}}}
	f := NewFunctions(raw)
	pf, err := f.Open(0)
	if err != nil {
		t.Fatal(err)
	}
	vf, err := f.Open(1)
	if err != nil {
		t.Fatal(err)
	}
	pn, vn := &notificationCount{}, &notificationCount{}
	f.SetNotifier(0, pn)
	f.SetNotifier(1, vn)
	raw.rx = []device.Message{{From: "s", Data: encode(1, make([]byte, 60))}}
	if _, ok := pf.TryReceive(); ok {
		t.Fatal("PF consumed VF packet")
	}
	if vn.calls != 1 || pn.calls != 0 {
		t.Fatalf("wrong wake targets: PF=%d VF=%d", pn.calls, vn.calls)
	}
	if _, ok := vf.TryReceive(); !ok {
		t.Fatal("VF lost demultiplexed packet")
	}
	if _, ok := pf.TryReceive(); ok || pn.calls != 0 {
		t.Fatal("empty receive scheduled more work")
	}
}

func TestRouterSignalsPacketAfterWorkerDemultiplexesIt(t *testing.T) {
	raw := &peers{rx: []device.Message{{From: "host", Data: encode(0, make([]byte, 60))}}}
	r := NewRouter(raw)
	n := &notificationCount{}
	r.SetNotifier(n)
	if _, ok := r.Control().TryReceive(); ok {
		t.Fatal("worker consumed packet")
	}
	if n.calls != 1 {
		t.Fatalf("packet wakeups=%d", n.calls)
	}
	if _, ok := r.Packets().TryReceive(); !ok {
		t.Fatal("packet lost")
	}
	if _, ok := r.Packets().TryReceive(); ok || n.calls != 1 {
		t.Fatal("idle router scheduled itself")
	}
}

func TestServerContinuesAfterRejectedPacketBudget(t *testing.T) {
	raw := &peers{members: []device.PeerInfo{{ID: "host", Port: "host"}}}
	for range 33 {
		raw.rx = append(raw.rx, device.Message{From: "host", Data: encode(0, make([]byte, 60))[:17]})
	}
	raw.rx = append(raw.rx, device.Message{From: "host", Data: encode(0, make([]byte, 60))})
	r := NewRouter(raw)
	n := &notificationCount{}
	r.SetNotifier(n)
	b := NewBAR(r.Packets())
	b.HandleEvents()
	if n.calls != 1 || b.rxLength != 0 {
		t.Fatalf("bounded drain did not request a continuation: wakeups=%d length=%d", n.calls, b.rxLength)
	}
	b.HandleEvents()
	if b.rxLength != 60 {
		t.Fatal("valid frame was stranded behind rejected packets")
	}
	b.Write(RXAck, 1, 8)
	b.Write(EventAck, b.Read(EventSequence, 8), 8)
	if b.IRQ() || n.calls != 1 {
		t.Fatal("empty receive continued waking the backend")
	}
}
