// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build cgo

package model

import "testing"

func TestMailboxNativeDMABuffers(t *testing.T) {
	m, mem := newTestModel(t)
	m.memory = borrowedMemory{mem}
	for range 2 {
		d := request(mem, 0, 0x100, 1024)
		status, err := m.command((*[commandStride]byte)(d))
		if err != nil || status != 0 {
			t.Fatalf("native command: %d %v", status, err)
		}
	}
}
