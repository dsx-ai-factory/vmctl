// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestVendorDropTIRToeplitz(t *testing.T) {
	m, mem, _, uid, _, _, _, rqn, _ := ownedReceiveFixture(t)
	rqt := steeringRequest(uid, 276)
	set(rqt[32:], "rqtc", "rqt_max_size", 1)
	set(rqt[32:], "rqtc", "rqt_actual_size", 1)
	binary.BigEndian.PutUint32(rqt[272:], rqn)
	rid := mustCommand(t, m, 0x916, rqt)
	// Live DOCA request: disp_type=1 at byte36, RQT at65, Toeplitz at68.
	in := steeringRequest(uid, 272)
	in[36] = 0x10
	binary.BigEndian.PutUint32(in[64:], rid)
	in[68] = 0x20
	tid := mustCommand(t, m, 0x900, in)
	rq, _ := m.resolveTIR(&flowEntry{kind: 2, destination: tid}, [512]byte{})
	if rq != rqn {
		t.Fatalf("resolved queue %d, want %d", rq, rqn)
	}
	// A drop queue has no posted receive WQE: no CQ publication or DMA.
	clear(mem.data[0x32000:0x32004])
	before := m.cqs[1].producer
	if consumed, err := m.receive(m.objects[resourceKey{0x908, rq}], make([]byte, 60), 0); err != nil || consumed {
		t.Fatalf("empty RQ: consumed=%v err=%v", consumed, err)
	}
	if m.cqs[1].producer != before {
		t.Fatal("empty drop RQ published CQE")
	}
	free := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(free[8:], rid)
	ownerStatus(t, m, 0x918, free, 16, 6)
	for _, fn := range []byte{0x10, 0x30} {
		in[68] = fn
		ownerStatus(t, m, 0x900, in, 16, 3)
	}
	in[68] = 0x20
	m.objects[resourceKey{0x916, rid}].owner++
	ownerStatus(t, m, 0x900, in, 16, 3)
	m.objects[resourceKey{0x916, rid}].owner--
	binary.BigEndian.PutUint32(free[8:], tid)
	mustCommand(t, m, 0x902, free)
	binary.BigEndian.PutUint32(free[8:], rid)
	mustCommand(t, m, 0x918, free)
	ownerStatus(t, m, 0x900, in, 16, 3)
}
