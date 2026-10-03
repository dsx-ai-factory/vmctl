// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestSharedKernelAnchorOwnership(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	target, _ := ownedTable(t, m, 0, 4, 0)
	anchor, group := ownedTable(t, m, 0xffff, 4, 1)
	in := entryJump(0xffff, anchor, group, target)
	in[24] = 0x80 // OFED steering_anchor_create_rule_goto_table IGNORE_FLOW_LEVEL.
	mustCommand(t, m, 0x936, in)
	foreign := append([]byte(nil), in...)
	binary.BigEndian.PutUint16(foreign[2:], uid)
	ownerStatus(t, m, 0x936, foreign, 16, 3)
	root := steeringRequest(0xffff, 64)
	root[16] = 4
	binary.BigEndian.PutUint32(root[20:], anchor)
	ownerStatus(t, m, 0x92f, root, 16, 3)
	other, _ := ownedTable(t, m, uid, 4, 2)
	bad := entryJump(0xffff, anchor, group, other)
	bad[24] = 0x80
	bad[7] = 1
	bad[27] = 5
	ownerStatus(t, m, 0x936, bad, 16, 3)
	stc := hwsRequest(uid, hwsSTC, 0, 144)
	stc[33] = 0xa
	sid := mustCommand(t, m, 0xa00, stc)
	mustCommand(t, m, 0xa01, stcModify(uid, sid, 0, 0x82, 3, anchor))
	req := steeringRequest(0xffff, 64)
	req[16] = 4
	binary.BigEndian.PutUint32(req[20:], anchor)
	mustCommand(t, m, 0x938, req)
	binary.BigEndian.PutUint32(req[24:], group)
	mustCommand(t, m, 0x934, req)
	clear(req[24:])
	ownerStatus(t, m, 0x931, req, 16, 6)
	mustCommand(t, m, 0xa01, stcModify(uid, sid, 0, 0x83, 3, 0))
	mustCommand(t, m, 0x931, req)
	ownerStatus(t, m, 0xa01, stcModify(uid, sid, 0, 0x82, 3, anchor), 16, 3)
}

func TestSharedAnchorQueuedTrafficAndRevocation(t *testing.T) {
	m, mem, link, uid, uar, sqn, rtc, target, root, group := userEntryFixture(t)
	kernel, kgroup := ownedTable(t, m, 0, 4, 0)
	out := entryJump(0, kernel, kgroup, 0xffff)
	binary.BigEndian.PutUint32(out[832:], 0xffff)
	mustCommand(t, m, 0x936, out)
	anchor, agroup := ownedTable(t, m, 0xffff, 4, 1)
	jump := entryJump(0, anchor, agroup, kernel)
	jump[24] = 0x80
	mustCommand(t, m, 0x936, jump)
	stc := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:36])
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x82, 3, anchor))
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	frame := ethernetFrame()
	forward := func() {
		t.Helper()
		if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
			t.Fatal(err)
		}
	}
	forward()
	if len(link.tx) != 0 {
		t.Fatal("inactive rule forwarded")
	}
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 0, false, frame))
	forward()
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("shared continuation failed")
	}
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 2, true, frame))
	forward()
	if len(link.tx) != 1 {
		t.Fatal("deleted rule forwarded")
	}
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 4, false, frame))
	revoke := steeringRequest(0, 64)
	revoke[16] = 4
	binary.BigEndian.PutUint32(revoke[20:], anchor)
	mustCommand(t, m, 0x938, revoke)
	forward()
	if len(link.tx) != 1 {
		t.Fatal("revoked anchor forwarded")
	}
}

func TestKernelZeroUIDAdministersSharedAnchor(t *testing.T) {
	m, _ := sfManager(t)
	create := steeringRequest(0xffff, 64)
	create[16] = 4
	create[25] = 1
	create[27] = 7
	table := mustCommand(t, m, 0x930, create)
	// fs_cmd.c leaves UID zero for group/FTE/destroy, despite shared CREATE_FT.
	group := make([]byte, 1024)
	group[16] = 4
	binary.BigEndian.PutUint32(group[20:], table)
	binary.BigEndian.PutUint32(group[28:], 1)
	binary.BigEndian.PutUint32(group[36:], 1)
	gid := mustCommand(t, m, 0x933, group)
	rule := make([]byte, 832)
	rule[16] = 4
	binary.BigEndian.PutUint32(rule[20:], table)
	binary.BigEndian.PutUint32(rule[32:], 1)
	set(rule[64:], "flow_context", "group_id", uint64(gid))
	set(rule[64:], "flow_context", "action", 2)
	mustCommand(t, m, 0x936, rule)
	destroy := make([]byte, 64)
	destroy[16] = 4
	binary.BigEndian.PutUint32(destroy[20:], table)
	ownerStatus(t, m, 0x931, destroy, 16, 6)
	ownerStatus(t, m, 0x92f, destroy, 16, 3)
	uid := steeringUID(t, m)
	bad := append([]byte(nil), destroy...)
	binary.BigEndian.PutUint16(bad[2:], uid)
	ownerStatus(t, m, 0x931, bad, 16, 3)
	binary.BigEndian.PutUint32(destroy[32:], 1)
	mustCommand(t, m, 0x938, destroy)
	clear(destroy[32:])
	binary.BigEndian.PutUint32(destroy[24:], gid)
	mustCommand(t, m, 0x934, destroy)
	clear(destroy[24:])
	mustCommand(t, m, 0x931, destroy)
}
