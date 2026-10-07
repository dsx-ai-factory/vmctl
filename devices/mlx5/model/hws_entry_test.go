// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func userEntryFixture(t *testing.T) (*Model, *memory, *testLink, uint16, uint32, uint32, uint32, uint32, uint32, uint32) {
	t.Helper()
	m, mem, uid, uar, _, sqn, _ := devxQueueFixture(t)
	rtc := rtcRequest(t, m, uid, 0xb)
	binary.BigEndian.PutUint32(rtc[32:], get32(m.objects[resourceKey{0x904, sqn}].context[48:], "wq", "pd"))
	stc := hwsRequest(uid, hwsSTC, 0, 144)
	stc[12], stc[33] = 3, 0xb
	stcID := mustCommand(t, m, 0xa00, stc)
	binary.BigEndian.PutUint32(rtc[48:], stcID)
	for i, pos := range []byte{0, 3, 5, 6, 7} {
		action := byte(0)
		if i == 1 {
			action = 0x86
		}
		mustCommand(t, m, 0xa01, stcModify(uid, stcID, uint32(i), action, pos, 0))
	}
	rtcID := mustCommand(t, m, 0xa00, rtc)
	target := graphTable(t, m, uid, 1, true)
	mustCommand(t, m, 0x93c, rtcBind(uid, target, 0, rtcID))
	root, group := switchTestTable(t, m, 4)
	link := &testLink{}
	m.SetPacketLink(link)
	return m, mem, link, uid, uar, sqn, rtcID, target, root, group
}
func entryJump(uid uint16, table, group, target uint32) []byte {
	in := steeringRequest(uid, 840)
	in[16] = 4
	binary.BigEndian.PutUint32(in[20:], table)
	ctx := in[64:]
	set(ctx, "flow_context", "group_id", uint64(group))
	set(ctx, "flow_context", "action", 4)
	set(ctx, "flow_context", "destination_list_size", 1)
	binary.BigEndian.PutUint32(ctx[768:], 1<<24|target)
	return in
}
func userPostGTA(t *testing.T, m *Model, mem *memory, uar, sqn uint32, w []byte) {
	t.Helper()
	index := binary.BigEndian.Uint16(w[1:3])
	for i, b := range w {
		mem.data[0x50000+(int(index)*64+i)%256] = b
	}
	binary.BigEndian.PutUint32(mem.data[0x31004:], uint32(index+2))
	ringOwnedSQ(t, m, uar, sqn)
}
func TestHWSKernelFTEAuthorizesUserspacePacketEntry(t *testing.T) {
	m, mem, link, uid, uar, sqn, rtc, target, root, group := userEntryFixture(t)
	frame := ethernetFrame()
	forward := func() {
		t.Helper()
		if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
			t.Fatal(err)
		}
	}
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 0, false, frame))
	forward()
	if len(link.tx) != 0 {
		t.Fatal("unattached userspace rule received traffic")
	}
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	forward()
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("authorized userspace RTC did not forward unchanged packet")
	}
	if m.fdbRoot != root || m.tables[root].owner != 0 {
		t.Fatal("attachment replaced kernel root")
	}
	destroy := steeringRequest(uid, 64)
	destroy[16] = 4
	binary.BigEndian.PutUint32(destroy[20:], target)
	assertDestroyReference(t, m, 0x931, destroy)
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 2, true, frame))
	forward()
	if len(link.tx) != 1 {
		t.Fatal("queued rule deletion did not stop forwarding")
	}
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 4, false, frame))
	forward()
	if len(link.tx) != 2 {
		t.Fatal("queue reactivation failed")
	}
	revoke := steeringRequest(0, 64)
	revoke[16] = 4
	binary.BigEndian.PutUint32(revoke[20:], root)
	mustCommand(t, m, 0x938, revoke)
	forward()
	if len(link.tx) != 2 {
		t.Fatal("revoked entry still forwarded")
	}
	ownerStatus(t, m, 0x931, destroy, 16, 0)
	if m.fdbRoot != root {
		t.Fatal("target teardown removed kernel root")
	}
}

func TestHWSKernelEntryAuthorityAndAtomicErrors(t *testing.T) {
	m, _, _, uid, _, _, _, target, root, group := userEntryFixture(t)
	valid := entryJump(0, root, group, target)
	mustCommand(t, m, 0x936, valid)
	valid[7], valid[27] = 1, 4
	for _, at := range []int{4, 5, 8, 9, 10, 12, 14, 17, 18, 19, 20, 24, 28, 36, 832 + 4, 832 + 5, 832 + 6, 832 + 7} {
		bad := bytes.Clone(valid)
		bad[at] ^= 0x80
		ownerStatus(t, m, 0x936, bad, 16, 3)
		if m.tables[root].entries[0].destination != target {
			t.Fatal("malformed attachment replaced live target")
		}
	}
	other := steeringUID(t, m)
	for _, caller := range []uint16{uid, other} {
		ownerStatus(t, m, 0x936, entryJump(caller, root, group, target), 16, 3)
		// Even a valid user-owned source table cannot attach an RTC directly or
		// jump across UIDs. Kernel verbs authorization is required for this path.
		table := graphTable(t, m, caller, 0, false)
		in := steeringRequest(caller, 1024)
		in[16] = 4
		binary.BigEndian.PutUint32(in[20:], table)
		fg := mustCommand(t, m, 0x933, in)
		ownerStatus(t, m, 0x936, entryJump(caller, table, fg, target), 16, 3)
	}
	equal := graphTable(t, m, uid, 0, true)
	for _, target := range []uint32{equal, 0xffffff} {
		bad := bytes.Clone(valid)
		binary.BigEndian.PutUint32(bad[832:], 1<<24|target)
		ownerStatus(t, m, 0x936, bad, 16, 3)
	}
	// The exception is specific to the manager's local FDB, never NIC RX.
	nic := steeringRequest(0, 64)
	table := mustCommand(t, m, 0x930, nic)
	fgIn := steeringRequest(0, 1024)
	binary.BigEndian.PutUint32(fgIn[20:], table)
	fg := mustCommand(t, m, 0x933, fgIn)
	bad := entryJump(0, table, fg, target)
	bad[16] = 0
	ownerStatus(t, m, 0x936, bad, 16, 3)
	saved := m.switchID
	m.switchID = 0
	ownerStatus(t, m, 0x936, valid, 16, 3)
	m.switchID = saved
	m.parent = &Model{}
	ownerStatus(t, m, 0x936, valid, 16, 3)
	m.parent = nil
	if m.tables[root].entries[0].destination != target || m.fdbRoot != root {
		t.Fatal("failed authorization changed entry/root")
	}
}
func TestHWSKernelEntryReplacementReleasesTarget(t *testing.T) {
	m, _, _, uid, _, _, _, target, root, group := userEntryFixture(t)
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	other := steeringUID(t, m)
	replacement := graphTable(t, m, other, 2, true)
	update := entryJump(0, root, group, replacement)
	update[7] = 1
	ownerStatus(t, m, 0x936, update, 16, 3) // Unselected destination must not change.
	if m.tables[root].entries[0].destination != target {
		t.Fatal("zero selector replaced authorized target")
	}
	update[7], update[27] = 1, 4 // SET_FTE MODIFY, destination-list selector.
	mustCommand(t, m, 0x936, update)
	destroy := steeringRequest(uid, 64)
	destroy[16] = 4
	binary.BigEndian.PutUint32(destroy[20:], target)
	ownerStatus(t, m, 0x931, destroy, 16, 0)
	binary.BigEndian.PutUint16(destroy[2:], other)
	binary.BigEndian.PutUint32(destroy[20:], replacement)
	assertDestroyReference(t, m, 0x931, destroy)
	revoke := steeringRequest(other, 64)
	revoke[16] = 4
	binary.BigEndian.PutUint32(revoke[20:], root)
	ownerStatus(t, m, 0x938, revoke, 16, 3)
	binary.BigEndian.PutUint16(revoke[2:], 0)
	mustCommand(t, m, 0x938, revoke)
	ownerStatus(t, m, 0x931, destroy, 16, 0)
	m.resetResources()
	if len(m.tables) != 0 || len(m.userContexts) != 0 || m.fdbRoot != 0 {
		t.Fatal("reset retained entry authorization")
	}
}
