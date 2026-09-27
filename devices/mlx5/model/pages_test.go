// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

func managePages(t *testing.T, m *Model, modifier uint16, entries uint32, pages []uint64, outSize int) []byte {
	t.Helper()
	in := make([]byte, 16+8*len(pages))
	binary.BigEndian.PutUint16(in[6:8], modifier)
	if m.embedded {
		in[8] = 0x80
	}
	binary.BigEndian.PutUint32(in[12:16], entries)
	for i, page := range pages {
		binary.BigEndian.PutUint64(in[16+8*i:], page)
	}
	return firmware(t, m, opManagePages, in, outSize)
}

// Drivers that predate skipping empty boot-page gives, such as Ubuntu 24.04's
// 6.8 kernel and MLNX_OFED, give QUERY_PAGES's count even when it is zero.
// Real firmware accepts that; failing it aborts the driver's probe.
func TestManagePagesAcceptsZeroPageBootHandshake(t *testing.T) {
	m, _ := newTestModel(t)
	if out := managePages(t, m, 1, 0, nil, 16); out[0] != 4 {
		t.Fatalf("disabled function accepted pages: %x", out[:8])
	}
	if out := firmware(t, m, opEnableHCA, make([]byte, 16), 12); out[0] != 0 {
		t.Fatalf("enable: %x", out[:8])
	}
	for _, boot := range []uint16{1, 2} {
		query := make([]byte, 16)
		binary.BigEndian.PutUint16(query[6:8], boot)
		out := firmware(t, m, opQueryPages, query, 16)
		if out[0] != 0 || binary.BigEndian.Uint32(out[12:16]) != 0 {
			t.Fatalf("query pages op_mod %d: %x", boot, out)
		}
		if out := managePages(t, m, 1, 0, nil, 16); out[0] != 0 {
			t.Fatalf("zero-page give after op_mod %d: status %#x", boot, out[0])
		}
	}
}

func TestManagePagesGivesAndReturnsPages(t *testing.T) {
	m, _ := newTestModel(t)
	if out := firmware(t, m, opEnableHCA, make([]byte, 16), 12); out[0] != 0 {
		t.Fatalf("enable: %x", out[:8])
	}
	if out := managePages(t, m, 1, 2, []uint64{0x10000, 0x23000}, 16); out[0] != 0 {
		t.Fatalf("give: %x", out[:8])
	}
	if out := managePages(t, m, 0, 1, nil, 16); out[0] != 0 {
		t.Fatalf("allocation failure notice: %x", out[:8])
	}
	out := managePages(t, m, 2, 5, nil, 16+5*8)
	if out[0] != 0 || binary.BigEndian.Uint32(out[8:12]) != 2 || binary.BigEndian.Uint64(out[16:24]) != 0x23000 || binary.BigEndian.Uint64(out[24:32]) != 0x10000 {
		t.Fatalf("take: %x", out[:32])
	}
	if out := managePages(t, m, 2, 1, nil, 24); out[0] != 0 || binary.BigEndian.Uint32(out[8:12]) != 0 {
		t.Fatalf("take from empty pool: %x", out[:12])
	}
	for name, tc := range map[string]struct {
		modifier uint16
		entries  uint32
		pages    []uint64
		outSize  int
		status   byte
	}{
		"unaligned page":   {1, 1, []uint64{0x10001}, 16, 3},
		"missing entries":  {1, 2, []uint64{0x10000}, 16, 0x50},
		"unknown op_mod":   {3, 0, nil, 16, 3},
		"small take reply": {2, 2, nil, 16 + 8, 0x51},
	} {
		if out := managePages(t, m, tc.modifier, tc.entries, tc.pages, tc.outSize); out[0] != tc.status {
			t.Errorf("%s: status %#x, want %#x", name, out[0], tc.status)
		}
	}
	if out := managePages(t, m, 1, 1, []uint64{0x40000}, 16); out[0] != 0 {
		t.Fatalf("give: %x", out[:8])
	}
	if out := firmware(t, m, opDisableHCA, make([]byte, 16), 12); out[0] != 0 {
		t.Fatalf("disable: %x", out[:8])
	}
	if out := firmware(t, m, opEnableHCA, make([]byte, 16), 12); out[0] != 0 {
		t.Fatalf("re-enable: %x", out[:8])
	}
	if out := managePages(t, m, 2, 1, nil, 24); out[0] != 0 || binary.BigEndian.Uint32(out[8:12]) != 0 {
		t.Fatalf("pages survived disabling the function: %x", out[:12])
	}
}
