// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"fmt"
	"testing"
)

// Observed synchronous DOCA mix: QUERY_ADAPTER, QUERY_NIC_VPORT_CONTEXT,
// then QUERY_ESW_VPORT_CONTEXT for host vport 0 plus 63 SFs (0x8000..0x803e).
// This reproduces the mix, not DOCA's algorithm, order, transport or background traffic.
func discoveryFixture(t testing.TB, representors int) (*Model, [][]byte) {
	t.Helper()
	m, err := New(&memory{data: make([]byte, 1<<20), failRead: ^uint64(0), failWrite: ^uint64(0)})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.DeclareSFs(); err != nil {
		t.Fatal(err)
	}
	m.ConfigureHostFunctions(nil, true, false, 0, [6]byte{2, 0, 0, 0, 0, 2})
	m.SetSwitchManager(0x0200000012345678)
	m.enabled, m.initialized = true, true
	for i := 0; i < representors-1; i++ {
		input := sfRequest(uint16(SFBaseID+i), 16)
		binary.BigEndian.PutUint16(input, opAllocSF)
		output := make([]byte, 16)
		if err := m.dispatch(input, output); err != nil {
			t.Fatal(err)
		}
		if output[0] != 0 {
			t.Fatalf("SF allocation %d status=%x", i, output[0])
		}
	}
	var inputs [][]byte
	for _, op := range []uint16{0x101, 0x754} {
		input := make([]byte, 16)
		binary.BigEndian.PutUint16(input, op)
		inputs = append(inputs, input)
	}
	for i := 0; i < representors; i++ {
		input := make([]byte, 16)
		binary.BigEndian.PutUint16(input, 0x752)
		input[8] = 0x80
		if i > 0 {
			binary.BigEndian.PutUint16(input[10:], uint16(SFBaseID+i-1))
		}
		inputs = append(inputs, input)
	}
	return m, inputs
}

func TestDiscoveryQueryFixture(t *testing.T) {
	for _, count := range []int{1, 16, 64} {
		m, inputs := discoveryFixture(t, count)
		if len(inputs) != count+2 {
			t.Fatal("incorrect query count")
		}
		for _, input := range inputs {
			output := make([]byte, 272)
			if err := m.dispatch(input, output); err != nil {
				t.Fatal(err)
			}
			if output[0] != 0 {
				t.Fatalf("representors=%d query=%x status=%x", count, input, output[0])
			}
		}
	}
}

func BenchmarkDiscoveryQueries(b *testing.B) {
	for _, count := range []int{1, 16, 64} {
		for _, builds := range []int{1, 95} {
			b.Run(fmt.Sprintf("representors=%d/builds=%d", count, builds), func(b *testing.B) {
				m, inputs := discoveryFixture(b, count)
				output := make([]byte, 272)
				b.ReportAllocs()
				b.ResetTimer()
				for b.Loop() {
					for i := 0; i < builds; i++ {
						for _, input := range inputs {
							clear(output)
							if err := m.dispatch(input, output); err != nil {
								b.Fatal(err)
							}
							if output[0] != 0 {
								b.Fatalf("query=%x status=%x", input, output[0])
							}
						}
					}
				}
				b.ReportMetric(float64(len(inputs)*builds), "commands/op")
			})
		}
	}
}
