// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"strings"
	"testing"
)

func TestPrebootFaultDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name, detail string
		prepare      func(*Model, *memory, *testLink)
	}{
		{"invalid-cq", "completion queue address is zero or overflows", func(m *Model, _ *memory, _ *testLink) { m.WritePreboot(0x216c, 0) }},
		{"invalid-tx-ring", "capacity=64 pending=65", func(m *Model, _ *memory, _ *testLink) { m.WritePreboot(0x2188, 65<<8) }},
		{"invalid-rx-ring", "capacity=64 pending=65", func(m *Model, _ *memory, _ *testLink) { m.WritePreboot(0x21c8, 65<<8) }},
		{"invalid-tx-wqe", "opcode=0x0 counter=0 qpn_ds=0x0 inline_header=0 key=0x0 length=0 address=0x0", func(m *Model, _ *memory, _ *testLink) { m.WritePreboot(0x2188, 1<<8) }},
		{"invalid-rx-wqe", "key=0x100 capacity=16 frame_length=60 address=0x62000", func(m *Model, mem *memory, l *testLink) {
			prebootReceive(mem, 0)
			binary.BigEndian.PutUint32(mem.data[0x42000:], 16)
			m.WritePreboot(0x21c8, 1<<8)
			l.rx = append(l.rx, bytes.Repeat([]byte{255}, 60))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, mem, l := prebootFixture(t)
			var lines []string
			m.ResourceTrace = func(format string, args ...any) { lines = append(lines, fmt.Sprintf(format, args...)) }
			tc.prepare(m, mem, l)
			for range 3 {
				if err := m.HandleEvents(); err != nil {
					t.Fatal(err)
				}
			}
			if !m.preboot.fault || len(lines) != 1 {
				t.Fatalf("fault=%v logs=%v", m.preboot.fault, lines)
			}
			p := m.preboot
			want := fmt.Sprintf("mlx5 preboot-fault reason=%s active=true control=0xc0000000 tx_base=0x40000 tx_log=12 tx_producer=%d tx_consumer=0 rx_base=0x42000 rx_log=10 rx_producer=%d rx_consumer=0 cq_base=%#x cq_producer=0 detail=%s", tc.name, p.tx.producer, p.rx.producer, p.cqLow, tc.detail)
			if lines[0] != want {
				t.Fatalf("got %q\nwant %q", lines[0], want)
			}
			if len(l.tx) != 0 {
				t.Fatal("fault transmitted a frame")
			}
			// Disabling and re-enabling the interface starts a new fault episode.
			m.WritePreboot(0x14, 1<<8)
			m.WritePreboot(0x14, 1<<9)
			m.WritePreboot(0x2104, 3<<30)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if len(lines) != 2 || !strings.Contains(lines[1], "reason=invalid-cq") {
				t.Fatalf("new fault episode: %v", lines)
			}
		})
	}
}

func TestPrebootFaultWithLoggingDisabled(t *testing.T) {
	m, _, _ := prebootFixture(t)
	m.WritePreboot(0x216c, 0)
	if err := m.HandleEvents(); err != nil {
		t.Fatal(err)
	}
	if !m.preboot.fault {
		t.Fatal("logging changed fault behavior")
	}
}
