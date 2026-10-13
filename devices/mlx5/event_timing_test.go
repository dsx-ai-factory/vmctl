// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package mlx5

import (
	"bytes"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"log"
	"strings"
	"sync"
	"testing"
	"time"
)

type timingNotifier struct{ calls int }

func (n *timingNotifier) Notify() { n.calls++ }
func TestEventTimingCoalescingAndContinuation(t *testing.T) {
	var output bytes.Buffer
	next := &timingNotifier{}
	probe := &eventTiming{next: next, logger: log.New(&output, "", 0)}
	probe.Notify()
	first := time.Now().Add(-100 * time.Millisecond)
	probe.notified = first
	probe.Notify()
	if probe.notified != first || next.calls != 2 {
		t.Fatal("hint was replaced or forwarding lost")
	}
	finish := probe.begin()
	if !probe.notified.IsZero() {
		t.Fatal("hint not consumed")
	}
	probe.Notify()
	continuation := probe.notified
	finish.finish()
	if probe.notified != continuation {
		t.Fatal("continuation lost")
	}
	if !strings.Contains(output.String(), "model_hint=true wait_us=") {
		t.Fatalf("missing slow event: %s", output.String())
	}
}

func TestPeerTimingKeepsIndependentFirstHint(t *testing.T) {
	var out bytes.Buffer
	n := &timingNotifier{}
	p := &eventTiming{next: n, logger: log.New(&out, "", 0)}
	p.notifyPeer()
	first := time.Now().Add(-100 * time.Millisecond)
	p.peerNotified = first
	p.Notify()
	p.notifyPeer()
	if p.peerNotified != first {
		t.Fatal("coalesced peer timestamp replaced")
	}
	finish := p.begin()
	if !p.peerNotified.IsZero() {
		t.Fatal("peer hint not consumed")
	}
	p.notifyPeer()
	continuation := p.peerNotified
	finish.finish()
	if p.peerNotified != continuation {
		t.Fatal("peer continuation lost")
	}
	if !strings.Contains(out.String(), "peer_hint=true peer_wait_us=") {
		t.Fatalf("missing peer timing: %s", out.String())
	}
}

type timingPeers struct {
	device.Peers
	sub *timingSubscription
}

func (p timingPeers) Subscribe() device.PeerSubscription { return p.sub }

type timingSubscription struct {
	changes chan struct{}
	once    sync.Once
}

func (s *timingSubscription) Changes() <-chan struct{} { return s.changes }
func (s *timingSubscription) Close()                   { s.once.Do(func() { close(s.changes) }) }

type timingSignal chan struct{}

func (s timingSignal) Notify() { s <- struct{}{} }
func TestPeerTimingSubscriptionStops(t *testing.T) {
	sub := &timingSubscription{changes: make(chan struct{}, 1)}
	signal := make(timingSignal, 2)
	p := &eventTiming{next: signal}
	if err := p.startPeer(timingPeers{sub: sub}); err != nil {
		t.Fatal(err)
	}
	sub.changes <- struct{}{}
	select {
	case <-signal:
	case <-time.After(time.Second):
		p.closePeer()
		t.Fatal("peer notification not forwarded")
	}
	p.closePeer()
	p.closePeer()
	if _, ok := <-sub.changes; ok {
		t.Fatal("subscription not closed")
	}
}

func TestEventTimingAllocation(t *testing.T) {
	p := &eventTiming{logger: log.New(&bytes.Buffer{}, "", 0)}
	if n := testing.AllocsPerRun(1000, func() { p.begin().finish() }); n != 0 {
		t.Fatalf("timing callback: %g allocations", n)
	}
}

func BenchmarkEventTiming(b *testing.B) {
	p := &eventTiming{logger: log.New(&bytes.Buffer{}, "", 0)}
	b.ReportAllocs()
	for b.Loop() {
		p.begin().finish()
	}
}
