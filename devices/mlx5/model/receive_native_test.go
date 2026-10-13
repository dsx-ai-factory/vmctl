// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build cgo

package model

import (
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/testdma"
	"testing"
)

type borrowedMemory struct{ *memory }

func (m borrowedMemory) Read(address uint64, data []byte) error {
	testdma.Borrow(data)
	return m.memory.Read(address, data)
}
func (m borrowedMemory) Write(address uint64, data []byte) error {
	testdma.Borrow(data)
	return m.memory.Write(address, data)
}

func TestReceiveNativeDMABuffers(t *testing.T) {
	m, mem, rq, frame := receiveAllocationFixture(t, 1500, 6)
	m.memory = borrowedMemory{mem}
	receiveAllocationCycle(t, m, mem, rq, frame, frame)
	eq := &eventQueue{pages: []uint64{0x70000}, pageShift: 12, logSize: 2}
	if err := m.emitEvent(eq, 1, 0, [32]byte{}); err != nil {
		t.Fatal(err)
	}
}
