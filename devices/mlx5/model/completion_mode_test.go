// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestSendErrorOnlyCompletionMode(t *testing.T) {
	for _, tc := range []struct {
		name          string
		flags, opcode byte
		completions   uint32
	}{
		{"error only", 0, 0, 0},
		{"first error only", 4, 0, 0},
		{"always", 8, 0, 1},
		{"CQE and EQE", 12, 0, 1},
		{"first error reports invalid WQE", 4, 0xff, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, mem, _ := packetFixture(t)
			w := mem.data[0x50000:0x50040]
			w[3], w[11] = tc.opcode, tc.flags
			binary.BigEndian.PutUint32(w[4:], 1<<8|1)
			binary.BigEndian.PutUint32(mem.data[0x30014:], 1)
			if _, err := m.transmit(1, m.objects[resourceKey{0x904, 1}]); err != nil {
				t.Fatal(err)
			}
			if got := m.cqs[1].producer; got != tc.completions {
				t.Fatalf("CQEs=%d, want %d", got, tc.completions)
			}
		})
	}
}
