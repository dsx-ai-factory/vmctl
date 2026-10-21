// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestKernelBridgeSparseFDBIndexRange(t *testing.T) {
	m, _, uplink := packetFixture(t)
	m.sfSupported, m.switchID = true, 1
	query := make([]byte, 16)
	query[7] = 17
	caps := firmware(t, m, 0x100, query, 4112)
	if got := get(caps[80:144], "flow_table_prop_layout", "log_max_ft_size"); got != 20 {
		t.Errorf("kernel bridge requires 2^20 FDB indices; advertised log size %d", got)
	}
	tableRequest := make([]byte, 64)
	tableRequest[16], tableRequest[25], tableRequest[27] = 4, 3, 20
	// mlx5_esw_bridge_table_create enables reformatting on every bridge
	// table, including tables whose rules only match and forward packets.
	set(tableRequest[24:], "flow_table_context", "reformat_en", 1)
	table := mustCommand(t, m, 0x930, tableRequest)
	if len(m.tables[table].entries) != 0 || len(m.tables[table].indices) != 0 {
		t.Fatal("empty bridge table allocated flow entries")
	}
	// Linux bridge reserves the upper half of its million-index table for
	// untagged source-MAC rules; only populated entries consume model memory.
	groupRequest := make([]byte, 1024)
	groupRequest[16] = 4
	binary.BigEndian.PutUint32(groupRequest[20:], table)
	binary.BigEndian.PutUint32(groupRequest[32:], 524292)
	binary.BigEndian.PutUint32(groupRequest[36:], (1<<20)-1)
	groupRequest[63] = 9 // outer headers and misc2/C0
	mask := groupRequest[64:576]
	set(mask, "fte_match_set_lyr_2_4", "smac_47_16", 0xffffffff)
	set(mask, "fte_match_set_lyr_2_4", "smac_15_0", 0xffff)
	binary.BigEndian.PutUint32(mask[236:], 0xffff0000)
	group := mustCommand(t, m, 0x933, groupRequest)
	frame := ethernetFrame()
	rule := make([]byte, 840)
	rule[16] = 4
	binary.BigEndian.PutUint32(rule[20:], table)
	binary.BigEndian.PutUint32(rule[32:], (1<<20)-1)
	ctx := rule[64:]
	set(ctx, "flow_context", "group_id", uint64(group))
	set(ctx, "flow_context", "action", 4)
	set(ctx, "flow_context", "destination_list_size", 1)
	match := packetMatch(frame)
	copy(section(ctx, "flow_context", "match_value"), match[:])
	binary.BigEndian.PutUint32(ctx[768:], 0xffff)
	mustCommand(t, m, 0x936, rule)
	root := make([]byte, 64)
	root[16] = 4
	binary.BigEndian.PutUint32(root[20:], table)
	mustCommand(t, m, 0x92f, root)
	if ok, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil || !ok {
		t.Fatalf("bridge FDB forwarding failed: consumed=%v error=%v", ok, err)
	}
	if len(uplink.tx) != 1 || !bytes.Equal(uplink.tx[0], frame) || len(m.tables[table].entries) != 1 {
		t.Fatal("high-index bridge rule did not forward the original frame sparsely")
	}
	// Enabling the table does not authorize unsupported packet edits.
	set(ctx, "flow_context", "action", 4|0x10)
	binary.BigEndian.PutUint32(rule[32:], (1<<20)-2)
	ownerStatus(t, m, 0x936, rule, 16, 3)
	for _, flags := range []byte{0x40, 0x20, 0x10, 0xc0} {
		tableRequest[24] = flags
		ownerStatus(t, m, 0x930, tableRequest, 16, 3)
	}
	tableRequest[24] = 0x80
	tableRequest[27] = 21
	ownerStatus(t, m, 0x930, tableRequest, 16, 3)
	tableRequest[16], tableRequest[27] = 0, 16
	ownerStatus(t, m, 0x930, tableRequest, 16, 3)
	tableRequest[24], tableRequest[27] = 0, 17
	ownerStatus(t, m, 0x930, tableRequest, 16, 3)
	binary.BigEndian.PutUint32(groupRequest[32:], 1<<20)
	binary.BigEndian.PutUint32(groupRequest[36:], 1<<20)
	ownerStatus(t, m, 0x933, groupRequest, 16, 3)
}
