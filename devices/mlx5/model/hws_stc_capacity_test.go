// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestHWSMixedSimultaneousSTCPools(t *testing.T) {
	m, _ := sfManager(t)
	uid, other := steeringUID(t, m), steeringUID(t, m)
	in := hwsRequest(uid, hwsSTC, 0, 144)
	in[12] = 7
	ids := []uint32{}
	domains := []byte{0, 0xa, 0xb, 0xc}
	for i := 0; i < hwsSTCLimit/128; i++ {
		domain := domains[i%len(domains)]
		in[33] = domain
		ids = append(ids, mustCommand(t, m, 0xa00, in))
	}
	if len(m.hwsLeaves) != hwsSTCLimit {
		t.Fatal("mixed pools did not fill aggregate slots")
	}
	in[12] = 0
	ownerStatus(t, m, 0xa00, in, 16, 0xf)
	binary.BigEndian.PutUint16(in[2:], other)
	ownerStatus(t, m, 0xa00, in, 16, 0xf)
	for i, id := range ids {
		if id%128 != 0 || id > 2*hwsSTCLimit {
			t.Fatal("bad aligned namespace")
		}
		ownerStatus(t, m, 0xa03, hwsRequest(other, hwsSTC, id, 16), 16, 3)
		q := hwsRequest(uid, hwsSTC, id, 16)
		binary.BigEndian.PutUint32(q[12:], 127)
		out := ownerStatus(t, m, 0xa02, q, 144, 0)
		if out[33] != domains[i%len(domains)] {
			t.Fatal("domain alias")
		}
	}
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsSTC, ids[1], 16))
	binary.BigEndian.PutUint16(in[2:], other)
	in[12] = 7
	in[33] = 0xa
	if id := mustCommand(t, m, 0xa00, in); id != ids[1] {
		t.Fatal("range not reused")
	}
	ownerStatus(t, m, 0xa02, hwsRequest(uid, hwsSTC, ids[1], 16), 144, 3)
}
func TestHWSSTCFragmentedCapacity(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := hwsRequest(uid, hwsSTC, 0, 144)
	ids := make([]uint32, 256) // Bounded singleton fragmentation; fill remaining capacity with ranges.
	for i := range ids {
		ids[i] = mustCommand(t, m, 0xa00, in)
	}
	for i, id := range ids {
		if i%2 == 1 {
			mustCommand(t, m, 0xa03, hwsRequest(uid, hwsSTC, id, 16))
		}
	}
	in[12] = 7
	for range (hwsSTCLimit - 128) / 128 {
		base := mustCommand(t, m, 0xa00, in)
		for i, retained := range ids {
			if i%2 == 0 && retained >= base && retained < base+128 {
				t.Fatalf("range %d overlaps retained slot %d", base, retained)
			}
		}
	}
	ownerStatus(t, m, 0xa00, in, 16, 0xf)
	if len(m.hwsLeaves) != hwsSTCLimit {
		t.Fatal("sparse namespace inflated capacity")
	}
	for i, id := range ids {
		if i%2 == 0 {
			ownerStatus(t, m, 0xa02, hwsRequest(uid, hwsSTC, id, 16), 144, 0)
		}
	}
}

func TestHWSSTCLiveMixedPoolBudget(t *testing.T) {
	m, _ := sfManager(t)
	uid, other := steeringUID(t, m), steeringUID(t, m)
	in := hwsRequest(uid, hwsSTC, 0, 144)
	for _, d := range []byte{0xc, 0xa, 0xb} {
		in[12], in[33] = 7, d
		mustCommand(t, m, 0xa00, in)
	}
	in[12], in[33] = 0, 0xb
	first := mustCommand(t, m, 0xa00, in)
	mustCommand(t, m, 0xa00, in)
	in[12], in[33] = 7, 0
	nic := mustCommand(t, m, 0xa00, in) // Actual allocation rejected with 386/512 used.
	if len(m.hwsLeaves) != 514 || nic%128 != 0 {
		t.Fatal("mixed live pools miscounted")
	}
	// Retain the original live mixed geometry, then fill the shared remainder.
	binary.BigEndian.PutUint16(in[2:], other)
	remaining := hwsSTCLimit - 514
	for log := 10; log >= 0; log-- {
		in[12] = byte(log)
		for remaining >= 1<<log {
			mustCommand(t, m, 0xa00, in)
			remaining -= 1 << log
		}
	}
	if len(m.hwsLeaves) != hwsSTCLimit {
		t.Fatal("aggregate occupied slots differ from limit")
	}

	in[12] = 0
	ownerStatus(t, m, 0xa00, in, 16, 0xf)
	binary.BigEndian.PutUint16(in[2:], uid)
	ownerStatus(t, m, 0xa00, in, 16, 0xf)
	ownerStatus(t, m, 0xa03, hwsRequest(other, hwsSTC, first, 16), 16, 3)
	mustCommand(t, m, 0xa03, hwsRequest(uid, hwsSTC, first, 16))
	binary.BigEndian.PutUint16(in[2:], other)
	if got := mustCommand(t, m, 0xa00, in); got != first {
		t.Fatal("single slot not reclaimed")
	}
	ownerStatus(t, m, 0xa02, hwsRequest(uid, hwsSTC, first, 16), 144, 3)
	in[12] = 11
	ownerStatus(t, m, 0xa00, in, 16, 3) // Allocation maximum is 1024.
	q := make([]byte, 16)
	binary.BigEndian.PutUint16(q[6:], 0x37)
	out := firmware(t, m, 0x100, q, 4112)
	if out[17] != 13 || out[21] != 10 {
		t.Fatal("aggregate/allocation caps differ from storage")
	}
}
