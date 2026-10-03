// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func hwsRequest(uid, kind uint16, id uint32, size int) []byte {
	in := steeringRequest(uid, size)
	binary.BigEndian.PutUint16(in[6:], kind)
	binary.BigEndian.PutUint32(in[8:], id)
	return in
}

func TestHWSLeafLifecycle(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	other := steeringUID(t, m)
	for _, kind := range []uint16{0x18, 0x42} {
		in := hwsRequest(uid, kind, 0, 144)
		if kind == 0x42 {
			in[12], in[33] = 2, 0xa
		} else {
			in[35] = 61
			in[48], in[59], in[64], in[100], in[143] = 4, 6, 8, 0xff, 0x55
		}
		id := mustCommand(t, m, 0xa00, in)
		query := hwsRequest(uid, kind, id, 16)
		out := ownerStatus(t, m, 0xa02, query, 144, 0)
		if !bytes.Equal(out[16:], in[16:]) {
			t.Fatal("descriptor did not round trip")
		}
		foreign := hwsRequest(other, kind, id, 16)
		ownerStatus(t, m, 0xa02, foreign, 144, 3)
		ownerStatus(t, m, 0xa03, foreign, 16, 3)
		destroyUID := make([]byte, 16)
		binary.BigEndian.PutUint16(destroyUID[10:], uid)
		ownerStatus(t, m, 0xa06, destroyUID, 16, 6)
		if kind == 0x42 {
			binary.BigEndian.PutUint32(query[12:], 3)
			ownerStatus(t, m, 0xa02, query, 144, 0)
			ownerStatus(t, m, 0xa03, query, 16, 3)
			binary.BigEndian.PutUint32(query[12:], 4)
			ownerStatus(t, m, 0xa02, query, 144, 3)
			clear(query[12:])
		}
		modify := hwsRequest(uid, kind, id, 144)
		ownerStatus(t, m, 0xa01, modify, 16, 2)
		ownerStatus(t, m, 0xa03, query, 16, 0)
		ownerStatus(t, m, 0xa03, query, 16, 5)
	}
	destroyUID := make([]byte, 16)
	binary.BigEndian.PutUint16(destroyUID[10:], uid)
	ownerStatus(t, m, 0xa06, destroyUID, 16, 0)
}

func TestHWSLeafValidationIsAtomic(t *testing.T) {
	for _, kind := range []uint16{0x18, 0x42} {
		m, _ := sfManager(t)
		uid := steeringUID(t, m)
		valid := hwsRequest(uid, kind, 0, 144)
		reserved := []int{4, 5, 8, 13, 14, 15, 16, 23, 24, 32, 36, 56, 58, 60, 63, 72, 99}
		if kind == 0x42 {
			valid[33] = 0xb
			reserved = append(reserved, 34, 143)
		} else {
			valid[35] = 61
			reserved = append(reserved, 33, 34)
		}
		for _, at := range reserved {
			in := bytes.Clone(valid)
			in[at] = 1
			ownerStatus(t, m, 0xa00, in, 16, 3)
			if len(m.hwsLeaves) != 0 {
				t.Fatalf("kind%x byte%d allocated on failure", kind, at)
			}
		}
		for _, log := range []byte{17, 31, 0x80, 0xff} {
			in := bytes.Clone(valid)
			in[12] = log
			ownerStatus(t, m, 0xa00, in, 16, 3)
		}
		in := bytes.Clone(valid)
		if kind == 0x42 {
			in[33] = 4
		} else {
			in[35] = 0
		}
		ownerStatus(t, m, 0xa00, in, 16, 3)
		if kind == 0x18 {
			in = bytes.Clone(valid)
			in[12] = 1
			ownerStatus(t, m, 0xa00, in, 16, 3)
		}
		ownerStatus(t, m, 0xa00, valid[:64], 16, 3)
		ownerStatus(t, m, 0xa00, valid, 12, 0x51)
		id := mustCommand(t, m, 0xa00, valid)
		query := hwsRequest(uid, kind, id, 16)
		ownerStatus(t, m, 0xa02, query, 16, 0x51)
		binary.BigEndian.PutUint32(query[12:], 0x80000000)
		ownerStatus(t, m, 0xa02, query, 144, 3)
		clear(query[12:])
		ownerStatus(t, m, 0xa03, append(query, 0), 16, 3)
		out := ownerStatus(t, m, 0xa02, query, 144, 0)
		if !bytes.Equal(out[16:], valid[16:]) {
			t.Fatal("failed command mutated descriptor")
		}
		ownerStatus(t, m, 0x103, make([]byte, 16), 16, 6)
		m.resetResources()
		if len(m.hwsLeaves) != 0 {
			t.Fatal("reset leaked leaf resources")
		}
	}
}

func TestHWSLeafRangeCapacityAndNamespaces(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := hwsRequest(uid, 0x42, 0, 144)
	in[12], in[33] = 6, 0xa
	bases := make([]uint32, 0, 4)
	for range 4 {
		bases = append(bases, mustCommand(t, m, 0xa00, in))
	}
	// Keep four small ranges for interior-ID/reuse/hole tests; fill the
	// remaining aggregate budget with large ranges instead of quadratic scans.
	remaining := hwsSTELimit - 256
	for remaining >= 1<<16 {
		in[12] = 16
		mustCommand(t, m, 0xa00, in)
		remaining -= 1 << 16
	}
	for log := byte(15); log > 0; log-- {
		if remaining&(1<<log) != 0 {
			in[12] = log
			mustCommand(t, m, 0xa00, in)
		}
	}
	in[12] = 6
	ownerStatus(t, m, 0xa00, in, 16, 0xf)
	if len(m.hwsLeaves) != hwsSTELimit {
		t.Fatal("range capacity changed on failure")
	}
	interior := hwsRequest(uid, 0x42, bases[0]+1, 16)
	ownerStatus(t, m, 0xa02, interior, 144, 3)
	ownerStatus(t, m, 0xa03, interior, 16, 3)
	// The same numerical ID cannot select a different object type.
	ownerStatus(t, m, 0xa02, hwsRequest(uid, 0x18, bases[0], 16), 144, 5)
	ownerStatus(t, m, 0xa03, hwsRequest(uid, 0x42, bases[1], 16), 16, 0)
	if got := mustCommand(t, m, 0xa00, in); got != bases[1] {
		t.Fatalf("reclaimed base%d want%d", got, bases[1])
	}
	// Smaller allocations can consume aligned holes without overlapping ranges.
	mustCommand(t, m, 0xa03, hwsRequest(uid, 0x42, bases[3], 16))
	in[12] = 0
	for range 64 {
		mustCommand(t, m, 0xa00, in)
	}
	ownerStatus(t, m, 0xa00, in, 16, 0xf)
	if len(m.hwsLeaves) != hwsSTELimit {
		t.Fatal("slot limit not enforced")
	}
	def := hwsRequest(uid, 0x18, 0, 144)
	def[35] = 61
	for range 256 {
		mustCommand(t, m, 0xa00, def)
	}
	ownerStatus(t, m, 0xa00, def, 16, 0xf)
}

func TestHWSLeavesPreserveFunctionAuthorityAndCapabilities(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := hwsRequest(uid, 0x42, 0, 144)
	in[33] = 0xa
	caps := m.maximumCaps()
	mustCommand(t, m, 0xa00, in)
	if m.maximumCaps() != caps {
		t.Fatal("leaf allocation advertised new capabilities")
	}
	kernel := hwsRequest(0, 0x42, 0, 144)
	kernel[33] = 0xb
	id := mustCommand(t, m, 0xa00, kernel)
	ownerStatus(t, m, 0xa02, hwsRequest(uid, 0x42, id, 16), 144, 3)
	// UID zero is an owner, not a bypass for userspace object ownership.
	ownerStatus(t, m, 0xa02, hwsRequest(0, 0x42, 1, 16), 144, 3)
	ownerStatus(t, m, 0xa00, hwsRequest(63, 0x42, 0, 144), 16, 3)
	m.switchID = 0
	ownerStatus(t, m, 0xa00, in, 16, 3)
	ownerStatus(t, m, 0xa02, hwsRequest(0, 0x42, id, 16), 144, 3)
	m.initialized = false
	ownerStatus(t, m, 0xa00, in, 16, 4)
}
