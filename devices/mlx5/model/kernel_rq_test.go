// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestKernelUMRReceiveResourceLifecycle(t *testing.T) {
	m, _, _ := packetFixture(t)
	xrcd := mustCommand(t, m, 0x80e, make([]byte, 16))
	in := make([]byte, 280)
	in[16] = 1 // two entries
	in[20] = 1 // 32-byte stride
	binary.BigEndian.PutUint32(in[20:24], uint32(in[20])<<24|xrcd)
	binary.BigEndian.PutUint32(in[24:28], 1) // CQ
	binary.BigEndian.PutUint32(in[40:44], 1) // PD
	binary.BigEndian.PutUint64(in[56:64], 0x30080)
	binary.BigEndian.PutUint64(in[272:], 0x70000)
	id := mustCommand(t, m, 0x705, in)
	bad := append([]byte(nil), in...)
	bad[16] = 15
	if out := firmware(t, m, 0x705, bad, 16); out[0] != 3 {
		t.Fatal("accepted oversized reserved SRQ")
	}
	free := make([]byte, 16)
	binary.BigEndian.PutUint32(free[8:12], id)
	mustCommand(t, m, 0x706, free)
	if out := firmware(t, m, 0x706, free, 16); out[0] != 5 {
		t.Fatal("double destroy accepted")
	}
	in = make([]byte, 280)
	for name, v := range map[string]uint64{"log_wq_sz": 1, "log_wq_stride": 5, "pd": 1, "dbr_addr": 0x30080} {
		set(in[80:], "wq", name, v)
	}
	in[33] = 0x10 // RMP ready
	binary.BigEndian.PutUint64(in[272:], 0x70000)
	id = mustCommand(t, m, 0x90c, in)
	binary.BigEndian.PutUint32(free[8:12], id)
	mustCommand(t, m, 0x90e, free)
}
