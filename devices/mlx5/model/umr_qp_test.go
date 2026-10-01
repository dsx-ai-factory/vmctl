// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestKernelUMRQPTransitions(t *testing.T) {
	m, _, _ := packetFixture(t)
	in := make([]byte, 280)
	c := in[24:256]
	c[1] = 12
	// Kernel REG_UMR defers its PD binding until RESET -> INIT.
	c[10] = 1 << 3
	binary.BigEndian.PutUint32(c[12:16], 2)
	binary.BigEndian.PutUint32(c[124:128], 1)
	binary.BigEndian.PutUint32(c[156:160], 1)
	binary.BigEndian.PutUint64(c[160:168], 0x30080)
	binary.BigEndian.PutUint64(in[272:], 0x70000)
	foreign := append([]byte(nil), in...)
	foreign[3] = 1
	if out := firmware(t, m, 0x500, foreign, 16); out[0] != 3 {
		t.Fatal("accepted userspace UMR QP")
	}
	id := mustCommand(t, m, 0x500, in)
	req := make([]byte, 272)
	binary.BigEndian.PutUint32(req[8:12], id)
	binary.BigEndian.PutUint32(req[28:32], 1)
	if out := firmware(t, m, 0x504, req, 16); out[0] != 4 {
		t.Fatal("accepted skipped QP states")
	}
	for _, op := range []uint16{0x502, 0x503, 0x504} {
		mustCommand(t, m, op, req)
	}
	if get(m.objects[resourceKey{0x500, id}].context, "sqc", "state") != 1 {
		t.Fatal("UMR QP not scheduled as SQ")
	}
	// UMR objects pin both CQs and the send UAR until destruction.
	for _, r := range []struct {
		op uint16
		id uint32
	}{{0x401, 1}, {0x803, 2}} {
		in := make([]byte, 16)
		binary.BigEndian.PutUint32(in[8:], r.id)
		if out := firmware(t, m, r.op, in, 16); out[0] != 6 {
			t.Fatalf("resource %x freed while bound", r.op)
		}
	}
	mustCommand(t, m, 0x50a, req[:16])
	mustCommand(t, m, 0x501, req[:16])
	in[25] = 0 // Reject general RDMA QPs.
	if out := firmware(t, m, 0x500, in, 16); out[0] != 3 {
		t.Fatal("accepted unsupported QP type")
	}
}
