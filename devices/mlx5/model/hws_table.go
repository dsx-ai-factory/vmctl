// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
)

// rtcTableCommand handles RTC tables. Only kernel-owned tables may become
// function roots; firmware groups/rules and ICM address queries remain unsupported.
// OFED flow_table_context.hws stores two RTC IDs at context bytes 24 and 28.
func (m *Model) rtcTableCommand(op uint16, in, out []byte) bool {
	id := binary.BigEndian.Uint32(in[20:24])
	table := m.tables[id]
	create := op == 0x930 && in[26]&0x80 != 0
	binding := op == 0x93c && binary.BigEndian.Uint16(in[14:16])&2 != 0
	if !create && !binding && (table == nil || !table.rtc) {
		return false
	}
	uid, owned := m.steeringOwner(in)
	if !owned || !m.sfSupported || m.switchID == 0 || (in[16] != 4 && in[16] != 0 && in[16] != 1) || !allZero(in[4:14]) || in[14] != 0 || !allZero(in[17:20]) {
		m.resourceFailure(out, 3)
		return true
	}
	if op != 0x930 && (table == nil || table.owner != uid || table.kind != in[16] || !table.rtc) {
		m.resourceFailure(out, 3)
		return true
	}
	if op == 0x930 && !create {
		m.resourceFailure(out, 3)
		return true
	}
	// Existing destruction checks also cover RTC miss references.
	if op == 0x931 {
		if len(in) != 64 || in[15] != 0 || !allZero(in[24:]) {
			m.resourceFailure(out, 3)
			return true
		}
		return false
	}
	if op == 0x92f && uid == 0 {
		if len(in) != 64 || in[15] != 0 || !allZero(in[24:]) {
			m.resourceFailure(out, 3)
			return true
		}
		return false // Only the kernel retains switch-root authority.
	}
	if op != 0x930 && op != 0x93c {
		m.resourceFailure(out, 2)
		return true
	}
	if len(in) != 64 || !allZero(in[56:]) {
		m.resourceFailure(out, 3)
		return true
	}
	ctx := in[24:64]
	if create {
		if id != 0 || in[15] != 0 || ctx[0] != 0 || ctx[1] == 255 || ctx[2] != 0x80 || ctx[3] > 16 || !allZero(ctx[4:24]) {
			m.resourceFailure(out, 3)
			return true
		}

	} else {
		selector := in[15]
		if selector == 0 || selector&^byte(3) != 0 || !allZero(ctx[1:4]) || ctx[4] != 0 || !allZero(ctx[8:24]) ||
			selector&1 == 0 && !allZero(ctx[:8]) || selector&2 == 0 && !allZero(ctx[24:32]) {
			m.resourceFailure(out, 3)
			return true
		}
	}
	refs := [2]uint32{binary.BigEndian.Uint32(ctx[24:28]), binary.BigEndian.Uint32(ctx[28:32])}
	if !create && in[15]&2 == 0 {
		refs = table.rtcs
	}
	if !create && in[15]&1 != 0 {
		action := ctx[0]
		target := binary.BigEndian.Uint32(ctx[4:8])
		switch action {
		case 0:
			// DPDK table.c resets the ordinary miss independently from RTC
			// bindings when ignore_flow_level_rtc_valid is supported.
			if target != 0 {
				m.resourceFailure(out, 3)
				return true
			}
		case 1:
			next := m.tables[target]
			if next == nil || next.owner != uid || next.kind != table.kind || next.vport != table.vport {
				m.resourceFailure(out, 3)
				return true
			}
		default:
			m.resourceFailure(out, 3)
			return true
		}
	}

	if (in[16] == 0 || in[16] == 1) && refs[1] != 0 {
		m.resourceFailure(out, 3)
		return true
	}
	for slot, rtc := range refs {
		if rtc == 0 {
			continue
		}
		obj := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
		direction := byte(0xa + slot)
		if in[16] == 0 || in[16] == 1 {
			direction = in[16]
		}
		// DPDK matcher.c: unified domain connects the SAME RTC in both
		// FT slots, preserving ingress C0/GVMI rather than rewriting direction.
		if obj != nil && obj.context[25] == 0xc {
			if in[16] != 4 || refs[0] == 0 || refs[0] != refs[1] {
				m.resourceFailure(out, 3)
				return true
			}
			direction = 0xc
		}
		if obj == nil || obj.owner != uid || obj.context[25] != direction {
			m.resourceFailure(out, 3)
			return true
		}
	}
	if create {
		if next := m.freeFlowTableID(in[16]); next != 0 {
			m.tables[next] = &flowTable{owner: uid, kind: in[16], rtc: true, rtcs: refs, context: bytes.Clone(ctx), groups: make(map[uint32]*flowGroup), entries: make(map[uint32]*flowEntry)}
			binary.BigEndian.PutUint32(out[8:12], next)
			return true
		}
		m.resourceFailure(out, 0xf)
		return true
	}

	// Validate the candidate without publishing either selected field. RTC miss
	// edges may connect same-level matcher end FTs (DPDK matcher.c); reject
	// graph cycles rather than imposing an invalid increasing-level constraint.
	candidate := *table
	candidate.rtcs = refs
	candidate.context = bytes.Clone(table.context)
	if in[15]&1 != 0 {
		candidate.context[0] = ctx[0]
		copy(candidate.context[4:8], ctx[4:8])
	}
	if !m.validRTCMissGraph(id, &candidate) {
		m.resourceFailure(out, 3)
		return true
	}
	// Publish both selected fields only after all references validate.
	table.rtcs = refs
	binary.BigEndian.PutUint32(table.context[24:28], refs[0])
	binary.BigEndian.PutUint32(table.context[28:32], refs[1])
	if in[15]&1 != 0 {
		table.context[0] = ctx[0]
		copy(table.context[4:8], ctx[4:8])
	}
	return true
}

// Only the miss transition is considered here. Rule-hit jumps remain subject
// to the bounded shared packet walker. FDB directions are independent: a
// cross-direction union must not reject graphs no packet can traverse.
func (m *Model) validRTCMissGraph(id uint32, candidate *flowTable) bool {
	for direction := 0; direction < 2; direction++ {
		seen := make(map[uint32]bool)
		next := id
		for next != 0 {
			if seen[next] {
				return false
			}
			seen[next] = true
			ft := m.tables[next]
			if next == id {
				ft = candidate
			}
			if ft == nil {
				return false
			}
			miss := uint32(0)
			if ft.rtc {
				slot := direction
				if ft.kind == 0 || ft.kind == 1 {
					slot = 0
				}
				if rtcID := ft.rtcs[slot]; rtcID != 0 {
					rtc := m.hwsLeaves[resourceKey{hwsRTC, rtcID}]
					if rtc == nil {
						return false
					}
					miss = binary.BigEndian.Uint32(rtc.context[44:48])
				}
			}
			if miss == 0 && get(ft.context, "flow_table_context", "table_miss_action") == 1 {
				miss = get32(ft.context, "flow_table_context", "table_miss_id")
			}
			next = miss
		}
	}
	return true
}
