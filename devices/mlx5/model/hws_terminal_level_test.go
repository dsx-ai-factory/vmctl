// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"testing"
)

func terminalFDBRequest(t *testing.T, uid uint16) []byte {
	t.Helper()
	in, err := hex.DecodeString("09300002000000000000000000000000040000000000000000ff0000000000000000000000000000000000000000000000000000000000000000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	binary.BigEndian.PutUint16(in[2:], uid)
	return in
}
func TestHWSFDBTerminalLevelCapturedForwardAndLifetime(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
	terminal := mustCommand(t, m, 0x930, terminalFDBRequest(t, uid))
	g := steeringRequest(uid, 1024)
	g[16] = 4
	binary.BigEndian.PutUint32(g[20:], terminal)
	gid := mustCommand(t, m, 0x933, g)
	in := steeringRequest(uid, 840)
	in[16] = 4
	binary.BigEndian.PutUint32(in[20:], terminal)
	ctx := in[64:]
	set(ctx, "flow_context", "group_id", uint64(gid))
	set(ctx, "flow_context", "action", 4)
	set(ctx, "flow_context", "destination_list_size", 1)
	binary.BigEndian.PutUint32(ctx[768:], 0xffff)
	mustCommand(t, m, 0x936, in)
	sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
	mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x82, 3, terminal))
	frame := ethernetFrame()
	w := gtaWQE(sq, rtc, 0, false, frame)
	binary.BigEndian.PutUint32(w[24:], 6)
	userPostGTA(t, m, mem, uar, sq, w)
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("terminal table failed real forwarding")
	}
	remove := steeringRequest(uid, 64)
	remove[16] = 4
	binary.BigEndian.PutUint32(remove[20:], terminal)
	assertDestroyReference(t, m, 0x931, remove)
	other := steeringUID(t, m)
	foreign := mustCommand(t, m, 0x930, terminalFDBRequest(t, other))
	ownerStatus(t, m, 0xa01, stcModify(uid, sid, 7, 0x82, 3, foreign), 16, 3)
	// A terminal table cannot use ordinary increasing-level continuation to level254.
	lower := terminalFDBRequest(t, uid)
	lower[25] = 254
	low := mustCommand(t, m, 0x930, lower)
	bad := terminalFDBRequest(t, uid)
	set(bad[24:], "flow_table_context", "table_miss_action", 1)
	set(bad[24:], "flow_table_context", "table_miss_id", uint64(low))
	ownerStatus(t, m, 0x930, bad, 16, 5)
	userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, true, frame))
	mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x83, 3, 0))
	mustCommand(t, m, 0x938, remove)
	binary.BigEndian.PutUint32(remove[24:], gid)
	mustCommand(t, m, 0x934, remove)
	clear(remove[24:28])
	mustCommand(t, m, 0x931, remove)
	ownerStatus(t, m, 0x931, remove, 16, 5)
}
func TestHWSFDBTerminalLevelCapabilityAndOtherDomains(t *testing.T) {
	m, _ := sfManager(t)
	q := make([]byte, 16)
	binary.BigEndian.PutUint16(q[6:], 0x11)
	out := firmware(t, m, 0x100, q, 4112)
	if out[0] != 0 || get(out[80:144], "flow_table_prop_layout", "max_ft_level") != 255 {
		t.Fatal("advertised FDB terminal changed")
	}
	mustCommand(t, m, 0x930, terminalFDBRequest(t, 0))
	for _, kind := range []byte{0, 1, 3} {
		limit := byte(128)
		if kind == 3 {
			limit = 64
		}
		in := make([]byte, 64)
		in[16] = kind
		in[25] = limit - 1
		mustCommand(t, m, 0x930, in)
		in[25] = limit
		ownerStatus(t, m, 0x930, in, 16, 3)
		in[25] = 255
		ownerStatus(t, m, 0x930, in, 16, 3)
	}
}
