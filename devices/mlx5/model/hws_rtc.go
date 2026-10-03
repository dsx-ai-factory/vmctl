// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "encoding/binary"

const hwsRTC = 0x41

// RTC descriptors follow OFED hws/prm.h. Hash update and by-offset/hash-split
// 8DW SELECT tables are supported. Linear/action tables remain unsupported; static ALWAYS reparse is supported.
func (m *Model) validRTC(uid uint16, ctx []byte) bool {
	// BY_OFFSET with one hash definer is the vendor hash-split mode. Its
	// lookup is Nx1 and ignores stored tags. num_hash_definer=0 would be an
	// action-STE table requiring explicit jump/chaining semantics, not this mode.
	// The low nibble is num_match_ste, not a reparse selector.
	if ctx[16]&0xf != 0 || ctx[16]&0x30 > 0x10 {
		return false
	}
	switch ctx[16] & 0xc0 {
	case 0:
		if ctx[21] != 0 {
			return false
		}
	case 0x40:
		if ctx[21] != 1 || ctx[22] != 0 {
			return false
		}
	default:
		return false // Other update modes remain unsupported.
	}
	if !allZero(ctx[:16]) || ctx[20] != 0 || ctx[22] > 7 || ctx[23] > hwsSTEAllocLog || int(ctx[22])+int(ctx[23]) > hwsSTEAllocLog || ctx[24] != 4 || (ctx[25] != 0 && ctx[25] != 1 && ctx[25] != 0xa && ctx[25] != 0xb && ctx[25] != 0xc) || !allZero(ctx[26:28]) || ctx[44] != 0 || !allZero(ctx[48:]) {
		return false
	}
	pd := binary.BigEndian.Uint32(ctx[16:20]) & 0xffffff
	if !m.resources[resourceKey{0x800, pd}] || m.resourceOwners[resourceKey{0x800, pd}] != uid {
		return false
	}
	if m.rtcDefiner(uid, binary.BigEndian.Uint32(ctx[28:32])) == nil {
		return false
	}
	for _, ref := range []struct {
		kind uint16
		at   int
	}{{hwsSTC, 32}, {hwsSTE, 36}} {
		id := binary.BigEndian.Uint32(ctx[ref.at:])
		obj := m.hwsLeaves[resourceKey{ref.kind, id}]
		if obj == nil || obj.owner != uid || id%obj.count != 0 || obj.context[17] != ctx[25] {
			return false
		}
	}
	ste := m.hwsLeaves[resourceKey{hwsSTE, binary.BigEndian.Uint32(ctx[36:40])}]
	offset := binary.BigEndian.Uint32(ctx[40:44])
	count := uint32(1) << (ctx[22] + ctx[23])
	if offset%count != 0 || offset >= ste.count || count > ste.count-offset {
		return false
	}
	miss := binary.BigEndian.Uint32(ctx[44:48])
	if miss != 0 {
		table := m.tables[miss]
		if table == nil || table.owner != uid || table.kind != hwsFlowTableKind(ctx[25]) || table.vport != 0 {
			return false
		}
	}
	return true
}

// RTC owns references to immutable allocation bases, PD, and its miss table.
func (m *Model) rtcReferences(kind uint16, id uint32) bool {
	if kind == 0x800 {
		for _, counter := range m.flowCounters {
			if counter.pd == id {
				return true
			}
		}
	}
	field := -1
	switch kind {
	case hwsDefiner:
		field = 28
	case hwsSTC:
		field = 32
	case hwsSTE:
		field = 36
	case 0x800:
		field = 16
	case 0x930:
		field = 44
	}
	for key, obj := range m.hwsLeaves {
		if kind == 0x800 && key.kind == hwsARG && binary.BigEndian.Uint32(obj.context[16:20]) == id {
			return true
		}
		if key.kind == hwsRTC && field >= 0 {
			reference := binary.BigEndian.Uint32(obj.context[field : field+4])
			if field == 16 {
				reference &= 0xffffff
			}
			if reference == id {
				return true
			}
		}
	}
	if kind == hwsRTC {
		for _, table := range m.tables {
			if table.rtc && (table.rtcs[0] == id || table.rtcs[1] == id) {
				return true
			}
		}
	}
	return false
}

func hwsFlowTableKind(direction byte) byte {
	if direction == 0 || direction == 1 {
		return direction
	}
	return 4
}

// Vendor mirror RTCs use the queried firmware trivial_match_definer (ID0).
// DPDK matcher.c describes this as the default always-hit definer: zero mask
// produces an empty tag, but the STE must still have a programmed entry.
// Return a private immutable-by-use descriptor, never a mutable resource-map
// object. All nonzero IDs retain ordinary allocation ownership/lifetime.
func (m *Model) rtcDefiner(uid uint16, id uint32) *hwsLeaf {
	if id == 0 {
		return &hwsLeaf{count: 1, context: [128]byte{19: 61}}
	}
	leaf := m.hwsLeaves[resourceKey{hwsDefiner, id}]
	if leaf == nil || leaf.owner != uid {
		return nil
	}
	return leaf
}
