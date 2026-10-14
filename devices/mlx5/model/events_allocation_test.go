// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"fmt"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/statistics"
)

// A down port still drains incoming packets and reschedules receive work.
// This exercises the dispatcher without allocations from packet parsing or DMA.
type schedulerTestLink struct {
	id      int
	visits  *[]int
	drained bool
}

func (*schedulerTestLink) TryTransmit([]byte) bool { return false }
func (l *schedulerTestLink) TryReceive() ([]byte, bool) {
	if l.drained {
		return nil, false
	}
	if l.visits != nil {
		*l.visits = append(*l.visits, l.id)
	}
	return nil, true
}
func schedulerModels(count int, visits *[]int) []*Model {
	models := make([]*Model, count)
	for i := range models {
		models[i] = &Model{initialized: true, stats: &statistics.Counters{}, link: &schedulerTestLink{id: i, visits: visits}}
		if i > 0 {
			models[i].parent = models[0]
			models[i].sf = &subfunction{}
		}
		models[i].schedule(packetWork{model: models[i], kind: workReceive})
	}
	return models
}
func TestSchedulerSteadyAllocations(t *testing.T) {
	for _, count := range []int{2, 8, 65, 128} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			owner := schedulerModels(count, nil)[0]
			for range 10 {
				if err := owner.HandleEvents(); err != nil {
					t.Fatal(err)
				}
			}
			allocs := testing.AllocsPerRun(20, func() {
				for range 100 {
					if err := owner.HandleEvents(); err != nil {
						t.Fatal(err)
					}
				}
			})
			if allocs != 0 {
				t.Fatalf("steady dispatch with %d active queues: %g allocations", count, allocs)
			}
		})
	}
}
func TestSchedulerFIFOAfterCancellation(t *testing.T) {
	visits := make([]int, 0, 256)
	models := schedulerModels(3, &visits)
	owner := models[0]
	notifier := &eventCount{}
	owner.SetNotifier(notifier)
	if err := owner.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(visits) != 64 || notifier.calls.Load() != 1 {
		t.Fatalf("budget/continuation: visits=%d notifications=%d", len(visits), notifier.calls.Load())
	}
	for i, id := range visits {
		if id != i%3 {
			t.Fatalf("visit %d: got %d", i, id)
		}
	}
	models[1].cancelPacketWork()
	visits = visits[:0]
	if err := owner.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(visits) != 64 {
		t.Fatalf("visits=%d", len(visits))
	}
	for i, id := range visits {
		want := 2
		if i%2 == 1 {
			want = 0
		}
		if id != want {
			t.Fatalf("after cancellation visit %d: got %d want %d", i, id, want)
		}
	}
	// Drain, refill, and ensure repeated scheduling never duplicates work.
	for _, m := range models {
		m.link.(*schedulerTestLink).drained = true
	}
	if err := owner.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if len(owner.ready) != 0 || len(owner.queued) != 0 {
		t.Fatal("drained queues retained work")
	}
	visits = visits[:0]
	models[2].link.(*schedulerTestLink).drained = false
	for range 5 {
		models[2].schedule(packetWork{model: models[2], kind: workReceive})
	}
	if len(owner.ready) != 1 {
		t.Fatal("duplicate work scheduled")
	}
	if err := owner.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	for _, id := range visits {
		if id != 2 {
			t.Fatalf("unexpected refilled work %d", id)
		}
	}
}
func BenchmarkSchedulerSteady(b *testing.B) {
	for _, count := range []int{2, 8, 65, 128} {
		b.Run(fmt.Sprint(count), func(b *testing.B) {
			owner := schedulerModels(count, nil)[0]
			for range 10 {
				if err := owner.HandleEvents(); err != nil {
					b.Fatal(err)
				}
			}
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				if err := owner.HandleEvents(); err != nil {
					b.Fatal(err)
				}
			}
		})
	}
}
