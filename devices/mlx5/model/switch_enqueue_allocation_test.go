// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"fmt"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

func enqueueAllocationFixture(size, flows int) (*Model, *allocationForwardLink, [][]byte) {
	m, link := allocationForwardModel()
	m.initialized = true
	m.stats = &statistics.Counters{}
	m.flowCounters = map[uint32]*flowCounter{1: {}}
	m.tables[1].entries[0].counter = 1
	frames := make([][]byte, flows)
	for i := range frames {
		frames[i] = make([]byte, size)
		copy(frames[i], ethernetFrame())
		frames[i][0] = byte(i)
	}
	return m, link, frames
}

func enqueueAllocationCycle(tb testing.TB, m *Model, frames [][]byte, metadata *[32]byte) {
	for range 8 {
		for _, frame := range frames {
			if !m.enqueueSwitchMetadata(0xffff, 0, frame, metadata, 0) {
				tb.Fatal("enqueue rejected")
			}
		}
	}
	for m.switchDepth != 0 {
		if err := m.HandleEvents(); err != nil {
			tb.Fatal(err)
		}
	}
}

func TestSwitchEnqueueDispatchAllocation(t *testing.T) {
	for _, size := range []int{60, 1500, 9000} {
		for _, flows := range []int{1, 8} {
			for _, metadata := range []*[32]byte{nil, {1, 2, 3}} {
				t.Run(fmt.Sprintf("size%d/flows%d/metadata%t", size, flows, metadata != nil), func(t *testing.T) {
					m, link, frames := enqueueAllocationFixture(size, flows)
					for range 10 {
						enqueueAllocationCycle(t, m, frames, metadata)
					}
					before := link.sent
					allocs := testing.AllocsPerRun(20, func() {
						for range 100 {
							enqueueAllocationCycle(t, m, frames, metadata)
						}
					})
					want := 21 * 100 * 8 * flows
					if link.sent-before != want || m.flowCounters[1].packets != uint64(link.sent) {
						t.Fatal("delivery/counter mismatch")
					}
					if allocs != 0 {
						t.Fatalf("enqueue and dispatch: %g allocations per 100 batches", allocs)
					}
				})
			}
		}
	}
}

func BenchmarkSwitchEnqueueDispatch(b *testing.B) {
	for _, size := range []int{1500, 9000} {
		b.Run(fmt.Sprint(size), func(b *testing.B) {
			m, _, frames := enqueueAllocationFixture(size, 1)
			metadata := &[32]byte{1, 2, 3}
			for range 10 {
				enqueueAllocationCycle(b, m, frames, metadata)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				enqueueAllocationCycle(b, m, frames, metadata)
			}
		})
	}
}

func TestSwitchEnqueueSnapshotsAndReusesFIFO(t *testing.T) {
	m, _, frames := enqueueAllocationFixture(1500, 1)
	frame := frames[0]
	metadata := &[32]byte{}
	next := uint32(0)
	enqueue := func() {
		next++
		metadata[0] = byte(next)
		frame[len(frame)-1] = byte(next)
		if !m.enqueueSwitchMetadata(0xffff, next, frame, metadata, 0) {
			t.Fatal("enqueue rejected")
		}
		metadata[0] = 0
		frame[len(frame)-1] = 0
	}
	for range 16 {
		enqueue()
	}
	q := m.switchFlows[flowKeyFor(frame)]
	// Keep the queue nonempty while exhausting its active tail repeatedly.
	for want := uint32(1); want <= 256; want++ {
		p := q.packets[0]
		match := switchMatch(p)
		if p.sqn != want || p.frame[len(p.frame)-1] != byte(want) || match[208] != byte(want) {
			t.Fatalf("FIFO/snapshot at %d: sqn=%d frame=%d metadata=%d", want, p.sqn, p.frame[len(p.frame)-1], match[208])
		}
		if _, err := (packetWork{model: m, kind: workSwitch}).run(); err != nil {
			t.Fatal(err)
		}
		enqueue()
	}
	for m.switchDepth > 0 {
		if err := m.HandleEvents(); err != nil {
			t.Fatal(err)
		}
	}
	for _, p := range q.buffer[:cap(q.buffer)] {
		if p.frame != nil || p.metadata != nil {
			t.Fatal("drained queue retains packet references")
		}
	}
}

// Exercise a rule installed through real HWS commands and a steering WQE,
// including tag extraction and RTC lookup, rather than a legacy table fixture.
func TestHWSSwitchEnqueueDispatchAllocation(t *testing.T) {
	for _, size := range []int{1500, 9000} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m, mem, _, sqn, rtc, table := gtaFixture(t)
			frame := make([]byte, size)
			copy(frame, ethernetFrame())
			postGTA(t, m, mem, sqn, gtaWQE(sqn, rtc, 0, false, frame))
			gtaRoot(t, m, table)
			link := &allocationForwardLink{}
			m.SetPacketLink(link)
			metadata := &[32]byte{1, 2, 3}
			cycle := func() {
				for range 8 {
					if !m.enqueueSwitchMetadata(0, 0, frame, metadata, 0) {
						t.Fatal("enqueue rejected")
					}
				}
				for m.switchDepth > 0 {
					if err := m.HandleEvents(); err != nil {
						t.Fatal(err)
					}
				}
			}
			for range 10 {
				cycle()
			}
			before := link.sent
			allocs := testing.AllocsPerRun(20, func() {
				for range 100 {
					cycle()
				}
			})
			if link.sent-before != 21*100*8 {
				t.Fatalf("HWS delivery count: %d", link.sent-before)
			}
			if allocs != 0 {
				t.Fatalf("HWS enqueue and dispatch: %g allocations per 100 batches", allocs)
			}
		})
	}
}

// The live ingress transfers owned buffers; cover acquire, enqueue, delivery,
// and release together so a zero result cannot hide allocations at that boundary.
func TestOwnedSwitchEnqueueDispatchAllocation(t *testing.T) {
	for _, size := range []int{1500, 9000} {
		t.Run(fmt.Sprint(size), func(t *testing.T) {
			m, link, frames := enqueueAllocationFixture(size, 1)
			cycle := func() {
				for range 8 {
					frame := device.AcquirePacket(size)
					copy(frame, frames[0])
					if !m.enqueueSwitchConsume(0xffff, 0, frame) {
						t.Fatal("enqueue rejected")
					}
				}
				for m.switchDepth > 0 {
					if err := m.HandleEvents(); err != nil {
						t.Fatal(err)
					}
				}
			}
			for range 10 {
				cycle()
			}
			before := link.sent
			allocs := testing.AllocsPerRun(20, func() {
				for range 100 {
					cycle()
				}
			})
			if link.sent-before != 21*100*8 {
				t.Fatalf("owned delivery count: %d", link.sent-before)
			}
			if allocs != 0 {
				t.Fatalf("owned enqueue and dispatch: %g allocations per 100 batches", allocs)
			}
		})
	}
}
