// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"testing"

	"github.com/nvidia-dev/vmctl/pkg/device"
)

func TestRouterSteadyAllocations(t *testing.T) {
	for _, queued := range []bool{false, true} {
		name := "direct"
		if queued {
			name = "demultiplexed"
		}
		t.Run(name, func(t *testing.T) {
			messages := []device.Message{{From: "server", Data: encode(0, make([]byte, 60))}, {From: "server", Data: encode(0, make([]byte, 9000))}}
			raw := &peers{}
			r := NewRouter(raw)
			packets, control := r.Packets(), r.Control()
			allocs := testing.AllocsPerRun(1000, func() {
				raw.rx = messages
				if queued {
					if _, ok := control.TryReceive(); ok {
						t.Fatal("packet routed as control")
					}
				}
				for _, want := range messages {
					got, ok := packets.TryReceive()
					if !ok || got.From != want.From || len(got.Data) != len(want.Data) || &got.Data[0] != &want.Data[0] {
						t.Fatal("packet lost, copied, or reordered")
					}
				}
			})
			if allocs != 0 {
				t.Fatalf("routing two warmed packets: %g allocations", allocs)
			}
		})
	}
	t.Run("empty", func(t *testing.T) {
		packets := NewRouter(&peers{}).Packets()
		if n := testing.AllocsPerRun(1000, func() {
			if _, ok := packets.TryReceive(); ok {
				t.Fatal("unexpected packet")
			}
		}); n != 0 {
			t.Fatalf("empty receive: %g allocations", n)
		}
	})
}

func BenchmarkRouterSteady(b *testing.B) {
	for _, queued := range []bool{false, true} {
		name := "direct"
		if queued {
			name = "demultiplexed"
		}
		b.Run(name, func(b *testing.B) {
			messages := []device.Message{{From: "server", Data: encode(0, make([]byte, 1514))}, {From: "server", Data: encode(0, make([]byte, 1514))}}
			raw := &peers{}
			r := NewRouter(raw)
			packets, control := r.Packets(), r.Control()
			run := func() {
				raw.rx = messages
				if queued {
					control.TryReceive()
				}
				for range messages {
					if _, ok := packets.TryReceive(); !ok {
						b.Fatal("packet lost")
					}
				}
			}
			run()
			b.ReportAllocs()
			b.ResetTimer()
			for range b.N {
				run()
			}
		})
	}
}

// Keep the interfaces live across calls, as the authority's channel poll does.
var retainedRouterChannels [5]device.Peers

func retainRouterChannels(r *Router) {
	retainedRouterChannels = [5]device.Peers{r.Control(), r.Packets(), r.Management(), r.Configuration(), r.HostFunctions()}
}

func TestRouterChannelAllocation(t *testing.T) {
	r := NewRouter(&peers{})
	defer func() { retainedRouterChannels = [5]device.Peers{} }()
	if n := testing.AllocsPerRun(1000, func() { retainRouterChannels(r) }); n != 0 {
		t.Fatalf("router channel access: %g allocations", n)
	}
}

func BenchmarkRouterChannels(b *testing.B) {
	r := NewRouter(&peers{})
	defer func() { retainedRouterChannels = [5]device.Peers{} }()
	b.ReportAllocs()
	for b.Loop() {
		retainRouterChannels(r)
	}
}
