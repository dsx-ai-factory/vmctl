// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestFlowCounterAdvertisedLogAllocation(t *testing.T) {
	m, mem, uid, uar, sq, key, small, _ := counterASOFixture(t)
	pd := m.flowCounters[small].pd
	d := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(d[8:], small)
	mustCommand(t, m, 0x93a, d)
	id := mustCommand(t, m, 0x939, counterPDRequest(uid, pd, 15))
	if len(m.flowCounters) != 32768 || id%32768 != 0 {
		t.Fatal("maximum aligned allocation")
	}
	ownerStatus(t, m, 0x939, counterPDRequest(uid, pd, 0), 16, 0xf)
	ownerStatus(t, m, 0x939, counterPDRequest(uid, pd, 16), 16, 3)
	other := steeringUID(t, m)
	ownerStatus(t, m, 0x939, counterPDRequest(other, pd, 15), 16, 3)
	pin := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(pin[8:], pd)
	ownerStatus(t, m, 0x801, pin, 16, 6)
	last := id + 32764
	m.flowCounters[last+3].packets = 55
	m.flowCounters[last+3].octets = 880
	w := counterASOWQE(sq, last, key, 0)
	clear(w[56:64])
	userPostGTA(t, m, mem, uar, sq, w)
	got := append(append([]byte{}, mem.data[0x60ffa:0x61000]...), mem.data[0x64000:0x6403a]...)
	if binary.BigEndian.Uint64(got[48:]) != 55 || binary.BigEndian.Uint64(got[56:]) != 880 {
		t.Fatal("upper-range ASO read")
	}
	binary.BigEndian.PutUint32(d[8:], id+1)
	ownerStatus(t, m, 0x93a, d, 16, 5)
	binary.BigEndian.PutUint32(d[8:], id)
	mustCommand(t, m, 0x93a, d)
	if reused := mustCommand(t, m, 0x939, counterPDRequest(uid, pd, 15)); reused != id {
		t.Fatal("range not reused")
	}
	in := make([]byte, 16)
	binary.BigEndian.PutUint16(in[6:], 0x41)
	caps := firmware(t, m, 0x100, in, 4112)
	if caps[0] != 0 || get(caps[16:], "cmd_hca_cap_2", "flow_counter_bulk_log_max_alloc") != 15 || get(caps[16:], "cmd_hca_cap_2", "flow_counter_bulk_log_granularity") != 0 {
		t.Fatal("counter log schema mismatch")
	}
	// Max/current must expose the same backed limits.
	in[7] = 0x40
	maximum := firmware(t, m, 0x100, in, 4112)
	if get(maximum[16:], "cmd_hca_cap_2", "flow_counter_bulk_log_max_alloc") != 15 {
		t.Fatal("max/current mismatch")
	}
}
