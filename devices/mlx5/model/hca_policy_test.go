// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"testing"
)

func TestHCADrainSignatureErrorPolicy(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled = true
	query := make([]byte, 16)
	query[7] = 1 // QUERY_HCA_CAP, current general capabilities.
	for _, value := range []byte{0, 1, 0} {
		caps := firmware(t, m, 0x100, query, 4112)
		request := append(make([]byte, 16), caps[16:]...)
		// DOCA 26.04 sets drain_sigerr unconditionally during Ethernet HCA
		// initialization. The captured driver request differs from QUERY's
		// response only at bit 0x20f (byte 0x41, least-significant bit).
		request[16+0x41] = request[16+0x41]&^1 | value
		if out := firmware(t, m, 0x109, request, 16); out[0] != 0 {
			t.Fatalf("set drain_sigerr=%d: status %x", value, out[0])
		}
		actual := firmware(t, m, 0x100, query, 4112)
		if !bytes.Equal(actual[16:], request[16:]) {
			t.Fatal("current HCA capabilities did not preserve the requested policy")
		}
	}
	maximum := firmware(t, m, 0x100, make([]byte, 16), 4112)
	if maximum[16+0x41]&1 == 0 {
		t.Fatal("maximum HCA capabilities do not advertise the writable policy")
	}
	// A policy write must not authorize unrelated offloads or partial updates.
	before := m.caps
	request := append(make([]byte, 16), firmware(t, m, 0x100, query, 4112)[16:]...)
	request[16+0x41] |= 1
	set(request[16:], "cmd_hca_cap", "roce", 1)
	if out := firmware(t, m, 0x109, request, 16); out[0] != 3 || m.caps != before {
		t.Fatal("invalid capabilities changed HCA policy or enabled unsupported RDMA")
	}
}

func TestQuerySpecialContextsWithoutRDMAMemoryKeys(t *testing.T) {
	m, _ := newTestModel(t)
	if out := firmware(t, m, 0x203, make([]byte, 16), 32); out[0] != 4 {
		t.Fatalf("uninitialized HCA query: %x", out)
	}
	m.enabled, m.initialized = true, true
	// The DOCA Ethernet driver queries these contexts unconditionally. None
	// of the optional reserved/dump/null memory-key capabilities is exposed.
	for _, name := range []string{"dump_fill_mkey", "null_mkey", "terminate_scatter_list_mkey", "repeated_mkey"} {
		if get(m.caps[:], "cmd_hca_cap", name) != 0 {
			t.Fatalf("unsupported memory-key capability %s", name)
		}
	}
	if out := firmware(t, m, 0x203, make([]byte, 16), 32); !allZero(out) {
		t.Fatalf("query did not report an empty special-context inventory: %x", out)
	}
	if len(m.mkeys) != 0 || m.keyAllows(0, 0, false) || m.keyAllows(0, 0, true) {
		t.Fatal("empty inventory created a memory key or granted DMA access")
	}
	for _, tc := range []struct {
		name    string
		in, out int
		byteAt  int
		status  byte
	}{
		{"short input", 15, 32, 0, 0x50},
		{"long input", 17, 32, 0, 0x50},
		{"short output", 16, 31, 0, 0x51},
		{"modifier", 16, 32, 7, 3},
		{"reserved header", 16, 32, 2, 3},
		{"reserved body", 16, 32, 8, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := make([]byte, tc.in)
			if tc.byteAt != 0 {
				in[tc.byteAt] = 1
			}
			if out := firmware(t, m, 0x203, in, tc.out); out[0] != tc.status {
				t.Fatalf("status %x, want %x", out[0], tc.status)
			}
		})
	}
}
