// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestVendorFlowCounterBudgetAndUpperRange(t *testing.T) {
	m, _ := sfManager(t)
	uid, other := steeringUID(t, m), steeringUID(t, m)
	in := steeringRequest(uid, 16)
	in[15] = 1
	var last uint32
	for range 256 {
		last = mustCommand(t, m, 0x939, in)
	}
	if len(m.flowCounters) != 32768 || last < 32768 {
		t.Fatal("counter capacity or aligned namespace incorrect")
	}
	ownerStatus(t, m, 0x939, in, 16, 0xf)
	m.flowCounters[last+127].packets = 7
	m.flowCounters[last+127].octets = 420
	q := steeringRequest(uid, 32)
	q[24] = 0x80
	binary.BigEndian.PutUint16(q[26:], 128)
	binary.BigEndian.PutUint32(q[28:], last)
	binary.BigEndian.PutUint16(q[2:], other)
	ownerStatus(t, m, 0x93b, q, 2064, 3)
	if m.flowCounters[last+127].packets != 7 {
		t.Fatal("foreign query cleared counter")
	}
	binary.BigEndian.PutUint16(q[2:], uid)
	out := ownerStatus(t, m, 0x93b, q, 2064, 0)
	if binary.BigEndian.Uint64(out[2048:]) != 7 || binary.BigEndian.Uint64(out[2056:]) != 420 || m.flowCounters[last+127].packets != 0 {
		t.Fatal("upper range query/clear failed")
	}
	d := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(d[8:], last)
	mustCommand(t, m, 0x93a, d)
	if got := mustCommand(t, m, 0x939, in); got != last {
		t.Fatal("range reuse")
	}
	caps := m.maximumCaps()
	if get(caps[:], "cmd_hca_cap", "max_flow_counter_15_0") != 32768 {
		t.Fatal("counter cap mismatch")
	}
	m.resetResources()
	if len(m.flowCounters) != 0 {
		t.Fatal("counter reset leak")
	}
}
