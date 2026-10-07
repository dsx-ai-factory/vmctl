// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
	"time"
)

func steeringRequest(uid uint16, size int) []byte {
	in := make([]byte, size)
	binary.BigEndian.PutUint16(in[2:], uid)
	return in
}
func steeringUID(t *testing.T, m *Model) uint16 {
	t.Helper()
	return uint16(mustCommand(t, m, 0xa04, make([]byte, 64)))
}
func ownedTable(t *testing.T, m *Model, uid uint16, kind, level byte) (uint32, uint32) {
	t.Helper()
	in := steeringRequest(uid, 64)
	in[16], in[25], in[27] = kind, level, 1
	table := mustCommand(t, m, 0x930, in)
	in = steeringRequest(uid, 1024)
	in[16] = kind
	binary.BigEndian.PutUint32(in[20:], table)
	binary.BigEndian.PutUint32(in[36:], 1)
	group := mustCommand(t, m, 0x933, in)
	return table, group
}
func ownedHeader(t *testing.T, m *Model, uid uint16) uint32 {
	t.Helper()
	in := metadataAlloc(16, 16, 0x1234)
	binary.BigEndian.PutUint16(in[2:], uid)
	return mustCommand(t, m, 0x940, in)
}
func ownedRule(uid uint16, table, group, header, counter, destination uint32) []byte {
	count := 0
	action := uint64(2)
	if destination != 0 {
		count++
		action = 4
	}
	if counter != 0 {
		count++
		action |= 8
	}
	if header != 0 {
		action |= 0x40
	}
	in := steeringRequest(uid, 832+8*count)
	in[16] = 4
	binary.BigEndian.PutUint32(in[20:], table)
	ctx := in[64:]
	set(ctx, "flow_context", "group_id", uint64(group))
	set(ctx, "flow_context", "action", action)
	set(ctx, "flow_context", "modify_header_id", uint64(header))
	at := 768
	if destination != 0 {
		set(ctx, "flow_context", "destination_list_size", 1)
		binary.BigEndian.PutUint32(ctx[at:], destination)
		ctx[at] = 1
		at += 8
	}
	if counter != 0 {
		set(ctx, "flow_context", "flow_counter_list_size", 1)
		binary.BigEndian.PutUint32(ctx[at:], counter)
	}
	return in
}
func ownerStatus(t *testing.T, m *Model, op uint16, in []byte, outSize int, want byte) []byte {
	t.Helper()
	out := firmware(t, m, op, in, outSize)
	if out[0] != want {
		t.Fatalf("op%x status%x want%x", op, out[0], want)
	}
	return out
}

func TestDevXOwnedSteeringGraph(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	first, fg := ownedTable(t, m, uid, 4, 0)
	second, sg := ownedTable(t, m, uid, 4, 1)
	header := ownedHeader(t, m, uid)
	counter := mustCommand(t, m, 0x939, steeringRequest(uid, 16))
	mustCommand(t, m, 0x936, ownedRule(uid, first, fg, header, 0, second))
	mustCommand(t, m, 0x936, ownedRule(uid, second, sg, 0, counter, 0))
	// Evaluate the isolated graph; no userspace command may attach a global root.
	frame := ethernetFrame()
	hit, match, evaluation, lookupErr := m.evaluateFlow(first, packetMatch(frame), frame, time.Now())
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	evaluation.commit()
	if hit != nil || binary.BigEndian.Uint32(match[236:]) != 0x12340000 {
		t.Fatal("owned SET-C0/table-jump/drop graph not executed")
	}
	q := steeringRequest(uid, 32)
	binary.BigEndian.PutUint32(q[28:], counter)
	out := ownerStatus(t, m, 0x93b, q, 32, 0)
	if binary.BigEndian.Uint64(out[16:]) != 1 || binary.BigEndian.Uint64(out[24:]) != uint64(len(frame)) {
		t.Fatal("owned counter did not record exact packet and byte count")
	}
	free := steeringRequest(uid, 16)
	binary.BigEndian.PutUint32(free[8:], header)
	ownerStatus(t, m, 0x941, free, 16, 6)
	binary.BigEndian.PutUint32(free[8:], counter)
	ownerStatus(t, m, 0x93a, free, 16, 6)
	contextFree := make([]byte, 16)
	binary.BigEndian.PutUint16(contextFree[10:], uid)
	ownerStatus(t, m, 0xa06, contextFree, 16, 6)
	root := steeringRequest(uid, 64)
	root[16] = 4
	binary.BigEndian.PutUint32(root[20:], first)
	ownerStatus(t, m, 0x92f, root, 16, 2)
	binary.BigEndian.PutUint16(root[2:], 0)
	ownerStatus(t, m, 0x92f, root, 16, 3)
	if m.fdbRoot != 0 || m.rootTable != 0 {
		t.Fatal("isolated userspace graph acquired kernel root")
	}
	for _, item := range []struct{ table, group uint32 }{{first, fg}, {second, sg}} {
		in := steeringRequest(uid, 64)
		in[16] = 4
		binary.BigEndian.PutUint32(in[20:], item.table)
		mustCommand(t, m, 0x938, in)
		binary.BigEndian.PutUint32(in[24:], item.group)
		mustCommand(t, m, 0x934, in)
		binary.BigEndian.PutUint32(in[24:], 0)
		mustCommand(t, m, 0x931, in)
		ownerStatus(t, m, 0x931, in, 16, 5)
	}
	binary.BigEndian.PutUint32(free[8:], header)
	mustCommand(t, m, 0x941, free)
	ownerStatus(t, m, 0x941, free, 16, 5)
	binary.BigEndian.PutUint32(free[8:], counter)
	mustCommand(t, m, 0x93a, free)
	ownerStatus(t, m, 0x93a, free, 16, 5)
	mustCommand(t, m, 0xa06, contextFree)
	ownerStatus(t, m, 0xa06, contextFree, 16, 5)
	ownerStatus(t, m, 0x939, steeringRequest(uid, 16), 16, 3)
}

func TestDevXSteeringCrossOwnerReferences(t *testing.T) {
	m, _ := sfManager(t)
	a, b := steeringUID(t, m), steeringUID(t, m)
	at, ag := ownedTable(t, m, a, 4, 0)
	bt, bg := ownedTable(t, m, b, 4, 1)
	kt, kg := ownedTable(t, m, 0, 4, 2)
	ah, bh, kh := ownedHeader(t, m, a), ownedHeader(t, m, b), ownedHeader(t, m, 0)
	ac := mustCommand(t, m, 0x939, steeringRequest(a, 16))
	bc := mustCommand(t, m, 0x939, steeringRequest(b, 16))
	kc := mustCommand(t, m, 0x939, make([]byte, 16))
	for _, tc := range []struct {
		uid                                 uint16
		table, group, header, counter, next uint32
	}{
		{a, at, ag, bh, 0, 0}, {a, at, ag, kh, 0, 0}, {0, kt, kg, ah, 0, 0},
		{a, at, ag, 0, bc, 0}, {a, at, ag, 0, kc, 0}, {0, kt, kg, 0, ac, 0},
		{a, at, ag, 0, 0, bt}, {a, at, ag, 0, 0, kt}, {b, bt, bg, 0, 0, kt},
	} {
		ownerStatus(t, m, 0x936, ownedRule(tc.uid, tc.table, tc.group, tc.header, tc.counter, tc.next), 16, 3)
	}
	if len(m.tables[at].entries) != 0 || len(m.tables[bt].entries) != 0 || len(m.tables[kt].entries) != 0 {
		t.Fatal("rejected cross-owner reference installed a rule")
	}
	for _, uid := range []uint16{0, b} {
		in := steeringRequest(uid, 16)
		binary.BigEndian.PutUint32(in[8:], ah)
		ownerStatus(t, m, 0x941, in, 16, 3)
		binary.BigEndian.PutUint32(in[8:], ac)
		ownerStatus(t, m, 0x93a, in, 16, 3)
		for _, op := range []uint16{0x931, 0x934, 0x938, 0x93c} {
			in = steeringRequest(uid, 64)
			in[16] = 4
			binary.BigEndian.PutUint32(in[20:], at)
			if op == 0x93c {
				in[15] = 1
			}
			ownerStatus(t, m, op, in, 16, 3)
		}
		in = steeringRequest(uid, 1024)
		in[16] = 4
		binary.BigEndian.PutUint32(in[20:], at)
		ownerStatus(t, m, 0x933, in, 16, 3)
		ownerStatus(t, m, 0x936, ownedRule(uid, at, ag, 0, 0, 0), 16, 3)
	}
	in := steeringRequest(a, 64)
	in[16] = 4
	in[24] = 1
	binary.BigEndian.PutUint32(in[28:], bt)
	ownerStatus(t, m, 0x930, in, 16, 5)
	in = steeringRequest(a, 64)
	in[16], in[15] = 4, 1
	binary.BigEndian.PutUint32(in[20:], at)
	in[24] = 1
	binary.BigEndian.PutUint32(in[28:], bt)
	ownerStatus(t, m, 0x93c, in, 16, 3)
}

func TestDevXCounterRangeOwnershipAtomicity(t *testing.T) {
	m, _ := sfManager(t)
	a, b := steeringUID(t, m), steeringUID(t, m)
	first := mustCommand(t, m, 0x939, steeringRequest(a, 16))
	second := mustCommand(t, m, 0x939, steeringRequest(b, 16))
	m.flowCounters[first].packets, m.flowCounters[second].packets = 7, 9
	for _, uid := range []uint16{a, b, 0} {
		query := steeringRequest(uid, 32)
		query[24] = 0x80
		binary.BigEndian.PutUint16(query[26:], 4)
		out := ownerStatus(t, m, 0x93b, query, 80, 3)
		if !allZero(out[16:]) || m.flowCounters[first].packets != 7 || m.flowCounters[second].packets != 9 {
			t.Fatal("foreign bulk query leaked or partially cleared counters")
		}
	}
	query := steeringRequest(b, 32)
	binary.BigEndian.PutUint32(query[28:], first)
	ownerStatus(t, m, 0x93b, query, 32, 3)
	binary.BigEndian.PutUint16(query[2:], a)
	out := ownerStatus(t, m, 0x93b, query, 32, 0)
	if binary.BigEndian.Uint64(out[16:]) != 7 {
		t.Fatal("same-owner read failed")
	}
}

func TestDevXKernelAuthorityAndHWSRejection(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	in := ingressRequest(0, 64)
	binary.BigEndian.PutUint16(in[2:], uid)
	ownerStatus(t, m, 0x930, in, 16, 3)
	in = metadataAlloc(16, 16, 1)
	in[12] = 3
	binary.BigEndian.PutUint16(in[2:], uid)
	ownerStatus(t, m, 0x940, in, 16, 3)
	for _, offset := range []int{24, 48} {
		in = steeringRequest(uid, 64)
		in[16] = 4
		in[offset] = 0x80
		ownerStatus(t, m, 0x930, in, 16, 3)
	}
	// Pattern objects are implemented, but this empty descriptor is malformed.
	// Unknown object types must still remain unsupported.
	for _, tc := range []struct {
		kind   uint16
		status byte
	}{{hwsPattern, 3}, {0xffff, 2}} {
		in = steeringRequest(uid, 64)
		binary.BigEndian.PutUint16(in[6:], tc.kind)
		ownerStatus(t, m, 0xa00, in, 16, tc.status)
	}
	// Read-only manager ESW queries retain UID validation and function authority.
	q := steeringRequest(uid, 16)
	ownerStatus(t, m, 0x752, q, 272, 0)
	m.switchID = 0
	ownerStatus(t, m, 0x752, q, 272, 3)
	in = steeringRequest(uid, 64)
	in[16] = 4
	ownerStatus(t, m, 0x930, in, 16, 3)
	// A NIC table is function-local and does not require e-switch authority.
	ownedTable(t, m, uid, 0, 0)
}

func TestDevXSteeringContextLifetimeAndBounds(t *testing.T) {
	for _, kind := range []string{"table", "header", "counter"} {
		t.Run(kind, func(t *testing.T) {
			m, _ := sfManager(t)
			uid := steeringUID(t, m)
			var id uint32
			var release uint16
			switch kind {
			case "table":
				in := steeringRequest(uid, 64)
				in[16] = 4
				id = mustCommand(t, m, 0x930, in)
				release = 0x931
			case "header":
				id = ownedHeader(t, m, uid)
				release = 0x941
			case "counter":
				id = mustCommand(t, m, 0x939, steeringRequest(uid, 16))
				release = 0x93a
			}
			in := make([]byte, 16)
			binary.BigEndian.PutUint16(in[10:], uid)
			ownerStatus(t, m, 0xa06, in, 16, 6)
			free := steeringRequest(uid, 16)
			binary.BigEndian.PutUint32(free[8:], id)
			if kind == "table" {
				free = steeringRequest(uid, 64)
				free[16] = 4
				binary.BigEndian.PutUint32(free[20:], id)
			}
			mustCommand(t, m, release, free)
			mustCommand(t, m, 0xa06, in)
		})
	}
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for range m.objectLimit(0x930) {
		in := steeringRequest(uid, 64)
		in[16] = 4
		mustCommand(t, m, 0x930, in)
	}
	in := steeringRequest(uid, 64)
	in[16] = 4
	ownerStatus(t, m, 0x930, in, 16, 0xf)
	for range modifyHeaderLimit {
		ownedHeader(t, m, uid)
	}
	in = metadataAlloc(16, 16, 1)
	binary.BigEndian.PutUint16(in[2:], uid)
	ownerStatus(t, m, 0x940, in, 16, 0xf)
	in = steeringRequest(uid, 16)
	in[15] = 1
	for range flowCounterLimit / flowCounterBulk {
		mustCommand(t, m, 0x939, in)
	}
	ownerStatus(t, m, 0x939, in, 16, 0xf)
	m.Reset()
	if len(m.tables) != 0 || len(m.modifyHeaders) != 0 || len(m.flowCounters) != 0 || len(m.userContexts) != 0 {
		t.Fatal("reset retained owned steering objects")
	}
}

func TestDevXSteeringCannotUseKernelTIRorRoots(t *testing.T) {
	m, _, _ := packetFixture(t)
	m.sfSupported, m.switchID = true, 1
	uid := steeringUID(t, m)
	td := mustCommand(t, m, 0x816, make([]byte, 16))
	in := make([]byte, 272)
	set(in[32:], "tirc", "transport_domain", uint64(td))
	set(in[32:], "tirc", "inline_rqn", 1)
	tir := mustCommand(t, m, 0x900, in)
	table, group := ownedTable(t, m, uid, 0, 0)
	in = steeringRequest(uid, 840)
	binary.BigEndian.PutUint32(in[20:], table)
	ctx := in[64:]
	set(ctx, "flow_context", "group_id", uint64(group))
	set(ctx, "flow_context", "action", 4)
	set(ctx, "flow_context", "destination_list_size", 1)
	binary.BigEndian.PutUint32(ctx[768:], tir)
	ctx[768] = 2
	ownerStatus(t, m, 0x936, in, 16, 3)
	kernel, _ := ownedTable(t, m, 0, 0, 0)
	root := make([]byte, 64)
	binary.BigEndian.PutUint32(root[20:], kernel)
	mustCommand(t, m, 0x92f, root)
	binary.BigEndian.PutUint16(root[2:], uid)
	root[7] = 1
	ownerStatus(t, m, 0x92f, root, 16, 2)
	if m.rootTable != kernel {
		t.Fatal("user reset altered the active kernel root")
	}
}

func TestDevXSteeringRejectedReplacementPreservesReferences(t *testing.T) {
	m, _ := sfManager(t)
	a, b := steeringUID(t, m), steeringUID(t, m)
	table, group := ownedTable(t, m, a, 4, 0)
	counter := mustCommand(t, m, 0x939, steeringRequest(a, 16))
	foreign := mustCommand(t, m, 0x939, steeringRequest(b, 16))
	mustCommand(t, m, 0x936, ownedRule(a, table, group, 0, counter, 0))
	in := ownedRule(a, table, group, 0, foreign, 0)
	in[7], in[27] = 1, 1
	ownerStatus(t, m, 0x936, in, 16, 3)
	if m.tables[table].entries[0].counter != counter {
		t.Fatal("rejected replacement changed live references")
	}
	in = steeringRequest(a, 16)
	binary.BigEndian.PutUint32(in[8:], counter)
	ownerStatus(t, m, 0x93a, in, 16, 6)
	// A CREATE miss target must also advance the table level, preventing cycles
	// composed of creation and later same-owner MODIFY commands.
	in = steeringRequest(a, 64)
	in[16], in[24], in[25] = 4, 1, 1
	binary.BigEndian.PutUint32(in[28:], table)
	ownerStatus(t, m, 0x930, in, 16, 5)
}
