// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package statistics records optional packet-path observations without reading
// guest memory or taking locks in the forwarding path.
package statistics

import (
	"sync"
	"sync/atomic"
	"time"
)

var clockOrigin = time.Now()

func monotonicNow() int64 { return time.Since(clockOrigin).Nanoseconds() + 1 }

type Metric int

const (
	RXPackets Metric = iota
	RXBytes
	TXPackets
	TXBytes
	RXInvalidFrame
	RXNoQueue
	RXNoBuffer
	RXInvalidProducer
	RXCompletionFull
	RXBufferTooSmall
	RXProtectionError
	SwitchIngressFull
	SwitchNoMatch
	SwitchUnavailable
	QueueFullDrops
	QueueFullRejections
	TXTransportWaits
	TXCompletionWaits
	TXLinkWaits
	Resets
	RXLinkDownDrops
	TXDisconnectedDrops
	TXInvalidDrops
	TXDisconnectedWaits
	TXInvalidRejections
	RXMalformedDrops
	RXWrongPeerDrops
	RXUnroutedDrops
	ResetDrops
	DiscardDrops
	QueueAccepted
	QueueDelivered
	metricCount
)

var names = [...]string{
	"rx_packets", "rx_bytes", "tx_packets", "tx_bytes",
	"rx_invalid_frame_drops", "rx_no_queue_drops", "rx_no_buffer_drops",
	"rx_invalid_producer_drops", "rx_completion_full_drops", "rx_buffer_too_small",
	"rx_protection_errors", "switch_ingress_full_drops", "switch_no_match_drops",
	"switch_unavailable_drops", "queue_full_drops", "queue_full_rejections",
	"tx_transport_waits", "tx_completion_waits", "tx_link_waits", "resets",
	"rx_link_down_drops",
	"tx_disconnected_drops", "tx_invalid_drops", "tx_disconnected_waits", "tx_invalid_rejections",
	"rx_malformed_drops", "rx_wrong_peer_drops", "rx_unrouted_drops", "reset_drops", "discard_drops", "queue_accepted", "queue_delivered",
}

type Counters struct {
	values       [metricCount]atomic.Uint64
	depth        atomic.Uint64
	peak         atomic.Uint64
	capacity     atomic.Uint64
	blockedSince atomic.Int64
	blockedNanos atomic.Uint64
}

// Add records an observation. Nil counters disable even atomic operations.
func (c *Counters) Add(metric Metric, n uint64) {
	if c != nil {
		c.values[metric].Add(n)
	}
}

func (c *Counters) Queue(depth uint64) {
	if c == nil {
		return
	}
	n := depth
	c.depth.Store(n)
	for previous := c.peak.Load(); n > previous; previous = c.peak.Load() {
		if c.peak.CompareAndSwap(previous, n) {
			break
		}
	}
}

// Capacity identifies the bounded software queue represented by this group.
func (c *Counters) Capacity(n uint64) {
	if c != nil {
		c.capacity.Store(n)
	}
}

// Blocked measures the interval from an observed full admission until the
// next non-full result or reset. It is an observation interval, not CPU time.
func (c *Counters) Blocked(full bool) { c.blockedAt(full, monotonicNow()) }
func (c *Counters) blockedAt(full bool, now int64) {
	if c == nil {
		return
	}
	if full {
		c.blockedSince.CompareAndSwap(0, now)
		return
	}
	if since := c.blockedSince.Swap(0); since != 0 && now > since {
		c.blockedNanos.Add(uint64(now - since)) // #nosec G115 -- Nonnegative monotonic timestamps and now > since bound the elapsed interval to a positive int64.
	}
}

// Collection belongs to one attachment. Groups are created only when a
// function/channel is declared, never for packet contents. Counters accumulate
// across device resets; queue depth is current and peak is lifetime maximum.
type Collection struct {
	mu      sync.Mutex
	groups  map[string]*Counters
	sources map[string]func() map[string]uint64
}

func (c *Collection) Group(name string) *Counters {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.groups == nil {
		c.groups = make(map[string]*Counters)
	}
	if c.groups[name] == nil {
		c.groups[name] = &Counters{}
	}
	return c.groups[name]
}

// Snapshot samples atomic counters independently, not as a transaction.
func (c *Collection) Snapshot() map[string]map[string]uint64 {
	out := make(map[string]map[string]uint64)
	if c == nil {
		return out
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for group, counters := range c.groups {
		values := make(map[string]uint64, len(names)+2)
		for i, name := range names {
			values[name] = counters.values[i].Load()
		}
		values["queue_depth"] = counters.depth.Load()
		values["queue_peak"] = counters.peak.Load()
		values["queue_capacity"] = counters.capacity.Load()
		values["blocked_ns"] = counters.blockedNanos.Load()
		if since := counters.blockedSince.Load(); since != 0 {
			values["blocked"] = 1
			if elapsed := monotonicNow() - since; elapsed > 0 {
				values["blocked_ns"] += uint64(elapsed)
			}
		} else {
			values["blocked"] = 0
		}
		out[group] = values
	}
	for name, source := range c.sources {
		out[name] = source()
	}
	return out
}

// Observe registers an atomic-only external source before traffic starts.
func (c *Collection) Observe(name string, source func() map[string]uint64) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.sources == nil {
		c.sources = make(map[string]func() map[string]uint64)
	}
	c.sources[name] = source
}
