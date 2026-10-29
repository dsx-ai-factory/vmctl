// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

// A host PF that is not SF-capable bounds its NIC queues and receive steering by its completion vectors, as VFs and
// SFs do, and advertises those limits; other functions keep theirs.
func TestHostPFObjectLimitsScaleWithVectors(t *testing.T) {
	m, _ := newTestModel(t)
	if !m.hostPF() {
		t.Fatal("a plain PF is the host PF")
	}
	for kind, want := range map[uint16]uint32{
		0x400: 1 + 2*MSIXVectors*5, 0x904: 2 * MSIXVectors * 4, 0x908: 1 + 2*MSIXVectors,
		0x900: 11 + 1 + 2*MSIXVectors, 0x916: 1 + 1 + 2*MSIXVectors,
	} {
		if got := m.objectLimit(kind); got < want {
			t.Fatalf("object %#x: limit %d < %d", kind, got, want)
		}
	}
	for name, kind := range map[string]uint16{
		"log_max_cq": 0x400, "log_max_sq": 0x904, "log_max_rq": 0x908, "log_max_tir": 0x900, "log_max_rqt": 0x916,
	} {
		if got, want := get(m.caps[:], "cmd_hca_cap", name), m.objectLimitLog(kind); got != want || got <= 6 {
			t.Fatalf("%s advertises %d, limit log %d", name, got, want)
		}
	}
	// Unchanged elsewhere: the DPU PF (SFs), the embedded manager and the DPU's stand-ins for remote host functions.
	sf, _ := sfManager(t)
	stand := &Model{initialized: true, remoteHostPort: true}
	embedded := &Model{embedded: true}
	for _, other := range []*Model{sf, stand, embedded} {
		if other.hostPF() {
			t.Fatalf("not a host PF: %+v", other.sfSupported)
		}
	}
	if got := stand.objectLimit(0x400); got != 64 {
		t.Fatalf("remote host stand-in CQ limit %d", got)
	}
	if got := embedded.objectLimit(0x904); got != 64 {
		t.Fatalf("embedded manager SQ limit %d", got)
	}
}

// A 24-CPU host's mlx5e needs 24 channels of five CQs plus a drop CQ, and an MTU change briefly doubles the channels:
// 241 CQs, where the old limit of 64 failed CREATE_CQ with "no resources" (status 0xf) at the 65th.
func TestHostPFCreatesCQsForTwentyFourCPUs(t *testing.T) {
	m, _ := newTestModel(t)
	eq := createTestEQ(t, m)
	const want = 2*24*5 + 1
	for n := 0; n < want; n++ {
		in := make([]byte, 280)
		ctx := in[16:80]
		for name, value := range map[string]uint64{
			"log_cq_size": 2, "uar_page": 2, "c_eqn_or_apu_element": uint64(eq), "dbr_addr": uint64(0x30000 + n*8),
		} {
			set(ctx, "cqc", name, value)
		}
		binary.BigEndian.PutUint64(in[272:], 0x40000)
		if out := firmware(t, m, 0x400, in, 16); out[0] != 0 {
			t.Fatalf("CREATE_CQ %d of %d: status %#x", n+1, want, out[0])
		}
	}
	if len(m.cqs) != want {
		t.Fatalf("%d CQs, want %d", len(m.cqs), want)
	}
}
