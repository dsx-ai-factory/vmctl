// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package mlx5

import (
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"log"
	"os"
	"sync"
	"time"
)

// eventTiming measures model-requested hints, not peer transport notifications.
// Keep the first hint when requests coalesce. Only slow callbacks write a log.
type eventTiming struct {
	mu                               sync.Mutex
	notified                         time.Time
	next                             device.Notifier
	logger                           *log.Logger
	peerNotified                     time.Time
	subscription                     device.PeerSubscription
	stop, done                       chan struct{}
	window                           time.Time
	samples, peerSamples             uint64
	maxWait, maxPeerWait, maxService time.Duration
}

func (t *eventTiming) Notify() {
	t.mu.Lock()
	if t.notified.IsZero() {
		t.notified = time.Now()
	}
	t.mu.Unlock()
	t.next.Notify()
}

// eventSample keeps one callback's timestamps separate from later notifications.
// Returning a value avoids allocating a closure on every frontend callback.
type eventSample struct {
	timing              *eventTiming
	started             time.Time
	wait, peerWait      time.Duration
	modelHint, peerHint bool
}

func (t *eventTiming) begin() eventSample {
	started := time.Now()
	t.mu.Lock()
	notified := t.notified
	peerNotified := t.peerNotified
	t.notified, t.peerNotified = time.Time{}, time.Time{}
	t.mu.Unlock()
	wait := time.Duration(0)
	if !notified.IsZero() {
		wait = started.Sub(notified)
	}
	peerWait := time.Duration(0)
	if !peerNotified.IsZero() {
		peerWait = started.Sub(peerNotified)
	}
	return eventSample{timing: t, started: started, wait: wait, peerWait: peerWait, modelHint: !notified.IsZero(), peerHint: !peerNotified.IsZero()}
}

func (s eventSample) finish() {
	t, started, wait, peerWait := s.timing, s.started, s.wait, s.peerWait
	service := time.Since(started)
	t.samples++
	if s.peerHint {
		t.peerSamples++
	}
	t.maxWait = max(t.maxWait, wait)
	t.maxPeerWait = max(t.maxPeerWait, peerWait)
	t.maxService = max(t.maxService, service)
	if t.window.IsZero() {
		t.window = started
	}
	if started.Sub(t.window) >= time.Second {
		t.logger.Printf("mlx5 event-summary pid=%d callbacks=%d peer_callbacks=%d max_model_wait_us=%d max_peer_wait_us=%d max_service_us=%d", os.Getpid(), t.samples, t.peerSamples, t.maxWait.Microseconds(), t.maxPeerWait.Microseconds(), t.maxService.Microseconds())
		t.window = started
		t.samples, t.peerSamples = 0, 0
		t.maxWait, t.maxPeerWait, t.maxService = 0, 0, 0
	}
	if wait >= 10*time.Millisecond || peerWait >= 10*time.Millisecond || service >= 10*time.Millisecond {
		t.logger.Printf("mlx5 event pid=%d model_hint=%t wait_us=%d service_us=%d peer_hint=%t peer_wait_us=%d", os.Getpid(), s.modelHint, wait.Microseconds(), service.Microseconds(), s.peerHint, peerWait.Microseconds())
	}
}

// startPeer adds a timestamped wakeup alongside the native subscription. It
// measures observation-to-callback time, not time before this goroutine wakes.
func (t *eventTiming) startPeer(peers device.Peers) error {
	observable, ok := peers.(device.ObservablePeers)
	if !ok {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "mlx5 peer timing requires observable peers"}
	}
	t.subscription = observable.Subscribe()
	t.stop, t.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(t.done)
		for {
			select {
			case <-t.stop:
				return
			case _, ok := <-t.subscription.Changes():
				if !ok {
					return
				}
				t.notifyPeer()
			}
		}
	}()
	return nil
}
func (t *eventTiming) notifyPeer() {
	t.mu.Lock()
	if t.peerNotified.IsZero() {
		t.peerNotified = time.Now()
	}
	t.mu.Unlock()
	t.next.Notify()
}
func (t *eventTiming) closePeer() {
	if t.stop == nil {
		return
	}
	close(t.stop)
	<-t.done
	t.subscription.Close()
	t.stop = nil
}
