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
