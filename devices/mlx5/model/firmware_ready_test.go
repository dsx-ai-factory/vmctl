// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"math/bits"
	"testing"
)

func TestFirmwareUnavailableBlocksGuestCommandsUntilPeerReturns(t *testing.T) {
	m, mem := newTestModel(t)
	ready := false
	m.SetFirmwareReady(func() bool { return ready })
	for _, available := range []bool{false, true, false, true} {
		ready = available
		status := bits.ReverseBytes32(uint32(m.Read(0x1fc, 4)))
		if (status&(1<<31) == 0) != available {
			t.Fatalf("available=%v initializing=%#x", available, status)
		}
		if (m.ReadPreboot(0x1fc)&(1<<31) == 0) != available {
			t.Fatal("preboot readiness disagrees")
		}
		d := request(mem, 0, 0x100, 16)
		writeBE(t, m, 0x18, 1)
		if (d[63]&1 == 0) != available {
			t.Fatalf("available=%v command ownership=%#x", available, d[63])
		}
	}
	ready = false
	m.Reset()
	if bits.ReverseBytes32(uint32(m.Read(0x1fc, 4)))&(1<<31) == 0 {
		t.Fatal("reset discarded readiness gate")
	}
}
