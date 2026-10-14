// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package packet

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

func dispatcherForTest(t *testing.T) (*peers, *Functions, []*Client, []*notificationCount) {
	t.Helper()
	raw := &peers{members: []device.PeerInfo{{ID: "d", Port: "dpu", Connected: true}}}
	f := NewFunctions(raw)
	clients := make([]*Client, 3)
	notifiers := make([]*notificationCount, 3)
	for i := range clients {
		var err error
		clients[i], err = f.OpenPeer(uint16(i), uint16(i), "dpu")
		if err != nil {
			t.Fatal(err)
		}
		notifiers[i] = &notificationCount{}
		f.SetNotifier(uint16(i), notifiers[i])
	}
	f.SetDispatcher(notifiers[0])
	return raw, f, clients, notifiers
}
func TestDispatcherTargetsAndCoalescesBatch(t *testing.T) {
	raw, f, c, n := dispatcherForTest(t)
	for range 100 {
		raw.rx = append(raw.rx, device.Message{From: "d", Data: encode(1, make([]byte, 60))})
	}
	if _, ok := c[2].TryReceive(); ok || len(raw.rx) != 100 {
		t.Fatal("child drained shared transport")
	}
	f.Dispatch()
	if n[0].calls != 0 || n[1].calls != 1 || n[2].calls != 0 {
		t.Fatalf("broadcast or repeated wakeups: %v %v %v", n[0], n[1], n[2])
	}
	for range 100 {
		if _, ok := c[1].TryReceive(); !ok {
			t.Fatal("packet stranded")
		}
	}
	f.Dispatch()
	if n[1].calls != 1 {
		t.Fatal("idle dispatch repeated wakeup")
	}
	// An arrival after a completed drain gets a fresh target notification.
	raw.rx = append(raw.rx, device.Message{From: "d", Data: encode(1, make([]byte, 60))})
	f.Dispatch()
	if n[1].calls != 2 {
		t.Fatal("arrival after drain lost wakeup")
	}
}
func TestDispatcherContinuesPastBudgetAndFullFunction(t *testing.T) {
	raw, f, c, n := dispatcherForTest(t)
	for range limits.SoftwareQueueDepth + 2 {
		raw.rx = append(raw.rx, device.Message{From: "d", Data: encode(1, make([]byte, 60))})
	}
	raw.rx = append(raw.rx, device.Message{From: "d", Data: encode(2, make([]byte, 60))})
	f.Dispatch()
	if len(raw.rx) == 0 || n[0].calls != 1 {
		t.Fatal("unbounded drain or missing continuation")
	}
	for len(raw.rx) > 0 {
		f.Dispatch()
	}
	if len(f.queues[1]) != limits.SoftwareQueueDepth {
		t.Fatal("full function capacity changed")
	}
	if _, ok := c[2].TryReceive(); !ok {
		t.Fatal("full function stranded other destination")
	}
}
func TestDispatcherWakesBlockedSenderAndConnectionChanges(t *testing.T) {
	raw, f, c, n := dispatcherForTest(t)
	raw.result = device.SendFull
	if c[1].TransmitResult(make([]byte, 60)) != device.SendFull {
		t.Fatal("sender did not block")
	}
	raw.result = device.SendQueued
	f.Dispatch()
	if n[1].calls != 1 || n[2].calls != 0 || n[0].calls != 0 {
		t.Fatal("capacity wakeup targeted wrong functions")
	}
	if c[1].TransmitResult(make([]byte, 60)) != device.SendQueued {
		t.Fatal("sender did not recover")
	}
	f.Dispatch()
	if n[1].calls != 1 {
		t.Fatal("recovered sender remained waiting")
	}
	for _, connected := range []bool{false, true} {
		raw.members[0].Connected = connected
		f.Dispatch()
	}
	if n[1].calls != 3 || n[2].calls != 2 {
		t.Fatal("disconnect/reconnect not delivered")
	}
	c[2].Close()
	raw.members[0].Connected = false
	f.Dispatch()
	if n[2].calls != 2 {
		t.Fatal("closed child notified")
	}
}
func TestDispatcherRejectsDownAndUnauthenticatedDestinations(t *testing.T) {
	raw, f, c, n := dispatcherForTest(t)
	c[1].SetReceiveReady(func() bool { return false })
	raw.rx = []device.Message{{From: "d", Data: encode(1, make([]byte, 60))}, {From: "unknown", Data: encode(2, make([]byte, 60))}, {From: "d", Data: encode(2, make([]byte, 60))}}
	f.Dispatch()
	if n[1].calls != 0 || n[2].calls != 1 || len(f.queues[1]) != 0 || len(f.queues[2]) != 1 {
		t.Fatal("routing validation changed")
	}
}

func TestDispatcherReconnectAfterCoalescedDisconnect(t *testing.T) {
	raw, f, c, n := dispatcherForTest(t)
	raw.members[0].Connected = false
	raw.result = device.SendDisconnected
	if c[1].TransmitResult(make([]byte, 60)) != device.SendDisconnected {
		t.Fatal("expected disconnected send")
	}
	if n[1].calls != 0 {
		t.Fatal("disconnected sender scheduled itself to spin")
	}
	// Disconnect and reconnect can coalesce before the parent sees either.
	raw.members[0].Connected = true
	raw.result = device.SendQueued
	f.Dispatch()
	if n[1].calls != 1 || n[2].calls != 0 {
		t.Fatal("reconnect stranded sender or woke idle child")
	}
}
