// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package device

import (
	"sync"
	"testing"
)

func TestPacketPoolSteadyState(t *testing.T) {
	for _, size := range []int{1514, 9000, 65536} {
		b := AcquirePacket(size)
		ReleasePacketConsume(b)
		if a := testing.AllocsPerRun(1000, func() { b := AcquirePacket(size); b[0] = 1; ReleasePacketConsume(b) }); a != 0 {
			t.Fatalf("size=%d allocations=%v", size, a)
		}
	}
}

func TestPacketPoolConcurrentOwners(t *testing.T) {
	var wg sync.WaitGroup
	for worker := 0; worker < 16; worker++ {
		wg.Add(1)
		go func(mark byte) {
			defer wg.Done()
			for i := 0; i < 1000; i++ {
				b := AcquirePacket(1514)
				for j := range b {
					b[j] = mark
				}
				for _, v := range b {
					if v != mark {
						t.Error("aliased owners")
						return
					}
				}
				ReleasePacketConsume(b)
			}
		}(byte(worker))
	}
	wg.Wait()
}

func BenchmarkPacketOwnership(b *testing.B) {
	for b.Loop() {
		p := AcquirePacket(1514)
		p[0] = 1
		ReleasePacketConsume(p)
	}
}

// A receive burst keeps buffers owned downstream until the burst drains.
// Repeated bursts must reuse that working set rather than allocate per packet.
func TestPacketPoolReusesLargeReceiveBurst(t *testing.T) {
	var frames [512][]byte
	allocations := testing.AllocsPerRun(5, func() {
		for i := range frames {
			frames[i] = AcquirePacket(65536)
			frames[i][0] = byte(i)
		}
		for i := range frames {
			if frames[i][0] != byte(i) {
				t.Fatal("in-flight buffers alias")
			}
			ReleasePacketConsume(frames[i])
			frames[i] = nil
		}
	})
	if allocations != 0 {
		t.Fatalf("allocations per warmed receive burst = %v, want 0", allocations)
	}
}
