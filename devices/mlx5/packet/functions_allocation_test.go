// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package packet

import (
	"fmt"
	"testing"

	"github.com/nvidia-dev/vmctl/pkg/device"
)

// Measure routing and draining separately from packet creation, copying, and
// peer-list allocation. The raw peer returns a stable membership slice.
func BenchmarkFunctionsQueueCycle(b *testing.B) {
	for _, size := range []int{1500, 9000} {
		for _, batch := range []int{1, 8, 64} {
			b.Run(fmt.Sprintf("size%d/batch%d", size, batch), func(b *testing.B) {
				raw := &peers{members: []device.PeerInfo{{ID: "d", Port: "dpu"}}}
				f := NewFunctions(raw)
				if _, err := f.OpenPeer(5, 5, "dpu"); err != nil {
					b.Fatal(err)
				}
				receiver := functionPeers{owner: f, function: 5}
				messages := make([]device.Message, batch)
				for i := range messages {
					messages[i] = device.Message{From: "d", Data: encode(5, make([]byte, size))}
				}
				cycle := func() {
					raw.rx = messages
					for _, want := range messages {
						got, ok := receiver.TryReceive()
						if !ok || got.From != want.From || &got.Data[0] != &want.Data[0] {
							b.Fatal("packet lost, copied, or reordered")
						}
					}
				}
				// Also exercise actual batched dispatch, which queues before draining.
				if batch > 1 {
					f.SetDispatcher(&notificationCount{})
					cycle = func() {
						raw.rx = messages
						f.Dispatch()
						for _, want := range messages {
							got, ok := receiver.TryReceive()
							if !ok || got.From != want.From || &got.Data[0] != &want.Data[0] {
								b.Fatal("packet lost, copied, or reordered")
							}
						}
					}
				}
				for range 10 {
					cycle()
				}
				b.ReportAllocs()
				b.ResetTimer()
				for range b.N {
					cycle()
				}
			})
		}
	}
}

func TestFunctionsQueueReuse(t *testing.T) {
	raw := &peers{members: []device.PeerInfo{{ID: "d", Port: "dpu"}}}
	f := NewFunctions(raw)
	var inputs [2][8]device.Message
	var readers [2]functionPeers
	for slot := range uint16(2) {
		if _, err := f.OpenPeer(slot, slot, "dpu"); err != nil {
			t.Fatal(err)
		}
		readers[slot] = functionPeers{f, slot}
		for j := range inputs[slot] {
			inputs[slot][j] = device.Message{From: "d", Data: encode(slot, make([]byte, 60))}
			if _, ok := f.route(inputs[slot][j]); !ok {
				t.Fatal("initial enqueue")
			}
		}
	}
	var head [2]int
	cycle := func() {
		for slot := range uint16(2) {
			for range 4 {
				want := inputs[slot][head[slot]%8]
				got, ok := readers[slot].TryReceive()
				if !ok || &got.Data[0] != &want.Data[0] {
					t.Fatal("FIFO/ownership")
				}
				if _, ok := f.route(want); !ok {
					t.Fatal("refill rejected")
				}
				head[slot]++
			}
		}
	}
	for range 100 {
		cycle()
	}
	if n := testing.AllocsPerRun(20, func() {
		for range 100 {
			cycle()
		}
	}); n != 0 {
		t.Fatalf("partial drain/refill allocations: %g", n)
	}
	f.Discard(0)
	if f.queues[0] != nil || f.queueBuffers[0] != nil || len(f.queues[1]) != 8 {
		t.Fatal("discard isolation/storage")
	}
	f.Reset()
	for i := range f.queues {
		if f.queues[i] != nil || f.queueBuffers[i] != nil {
			t.Fatal("reset retained storage")
		}
	}
}
