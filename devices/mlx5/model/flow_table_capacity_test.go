// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestFlowTableCapacityPerAdvertisedType(t *testing.T) {
	m, _ := sfManager(t)
	limit := m.objectLimit(0x930)
	nic := make([]byte, 64)
	for range limit {
		mustCommand(t, m, 0x930, nic)
	}
	ownerStatus(t, m, 0x930, nic, 16, 0xf)
	// Real anchor request: FDB level1 log_size7, kernel shared identity.
	anchor := steeringRequest(0xffff, 64)
	anchor[16] = 4
	anchor[25] = 1
	anchor[27] = 7
	first := mustCommand(t, m, 0x930, anchor)
	for i := uint32(1); i < limit; i++ {
		mustCommand(t, m, 0x930, anchor)
	}
	ownerStatus(t, m, 0x930, anchor, 16, 0xf)
	if len(m.tables) != int(2*limit) {
		t.Fatal("incorrect per-type occupancy")
	}
	free := steeringRequest(0xffff, 64)
	free[16] = 4
	binary.BigEndian.PutUint32(free[20:], first)
	mustCommand(t, m, 0x931, free)
	if id := mustCommand(t, m, 0x930, anchor); id != first {
		t.Fatalf("freed ID not reused: %d != %d", id, first)
	}
	ownerStatus(t, m, 0x930, nic, 16, 0xf)
	ingress := ingressRequest(0xffff, 64)
	for range limit {
		mustCommand(t, m, 0x930, ingress)
	}
	ownerStatus(t, m, 0x930, ingress, 16, 0xf)
	if len(m.tables) != int(3*limit) {
		t.Fatal("table types aliased global IDs")
	}
	for id := range m.tables {
		if id == 0 || id > 3*limit {
			t.Fatal("unbounded table ID")
		}
	}
	rtc := make([]byte, 64)
	rtc[26] = 0x80
	ownerStatus(t, m, 0x930, rtc, 16, 0xf)
	invalid := make([]byte, 64)
	tx := make([]byte, 64)
	tx[16] = 1
	for range limit {
		mustCommand(t, m, 0x930, tx)
	}
	ownerStatus(t, m, 0x930, tx, 16, 0xf)
	if len(m.tables) != int(4*limit) {
		t.Fatal("TX capacity overlapped another namespace")
	}
	for id := range m.tables {
		if id > 4*limit {
			t.Fatal("TX ID namespace overflow")
		}
	}
	invalid[16] = 2
	ownerStatus(t, m, 0x930, invalid, 16, 3)
	query := make([]byte, 16)
	query[7] = 17
	caps := firmware(t, m, 0x100, query, 4112)
	if uint32(1)<<get(caps[80:144], "flow_table_prop_layout", "log_max_ft_num") != limit {
		t.Fatal("FDB cap mismatch")
	}
}
