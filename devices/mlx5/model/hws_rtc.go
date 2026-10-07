// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"fmt"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

const hwsRTC = 0x41

// RTC descriptors follow OFED hws/prm.h. Hash update and by-offset/hash-split
// 8DW SELECT tables are supported. Indexed action tables are supported; linear match tables remain unsupported.
// validateRTC preserves the first failed condition without logging on packet paths.
func (m *Model) validateRTC(uid uint16, ctx []byte) error {
	fail := func(field string, actual, expected any) error {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 RTC validation failed", Fields: []diagnostic.Field{
			{Label: "owner UID", Value: fmt.Sprint(uid)},
			{Label: "field", Value: field},
			{Label: "actual", Value: fmt.Sprint(actual)},
			{Label: "expected", Value: fmt.Sprint(expected)},
			{Label: "RTC descriptor", Value: fmt.Sprintf("%x", ctx)},
		}}
	}
	if len(ctx) != 128 {
		return fail("context length", len(ctx), 128)
	}
	if ctx[16]&0xf != 0 {
		return fail("num_match_ste", ctx[16]&0xf, 0)
	}
	if ctx[16]&0x30 > 0x10 {
		return fail("reparse mode", ctx[16]&0x30, "0x00 or 0x10")
	}
	switch ctx[16] & 0xc0 {
	case 0:
		if ctx[21] != 0 {
			return fail("num_hash_definer (hash update)", ctx[21], 0)
		}
	case 0x40:
		if ctx[21] > 1 {
			return fail("num_hash_definer (BY_OFFSET)", ctx[21], "0 (action table) or 1 (hash-split)")
		}
		if ctx[22] != 0 {
			return fail("log_depth (BY_OFFSET)", ctx[22], 0)
		}
	default:
		return fail("update mode", fmt.Sprintf("%#x", ctx[16]&0xc0), "0x00 or 0x40")
	}
	if !allZero(ctx[:16]) {
		return fail("reserved bytes [0:16]", fmt.Sprintf("%x", ctx[:16]), "zero")
	}
	if ctx[20] != 0 {
		return fail("reserved byte 20", ctx[20], 0)
	}
	if ctx[22] > 7 {
		return fail("log_depth", ctx[22], "<= 7")
	}
	if ctx[23] > hwsSTEAllocLog {
		return fail("log_size", ctx[23], fmt.Sprintf("<= %d", hwsSTEAllocLog))
	}
	if int(ctx[22])+int(ctx[23]) > hwsSTEAllocLog {
		return fail("log_depth + log_size", int(ctx[22])+int(ctx[23]), fmt.Sprintf("<= %d", hwsSTEAllocLog))
	}
	if ctx[24] != 4 && ctx[24] != 5 {
		return fail("STE format", ctx[24], "4 or 5")
	}
	if ctx[25] != 0 && ctx[25] != 1 && ctx[25] != 0xa && ctx[25] != 0xb && ctx[25] != 0xc {
		return fail("table direction", fmt.Sprintf("%#x", ctx[25]), "0, 1, 0xa, 0xb, or 0xc")
	}
	if !allZero(ctx[26:28]) {
		return fail("reserved bytes [26:28]", fmt.Sprintf("%x", ctx[26:28]), "zero")
	}
	if ctx[44] != 0 {
		return fail("reserved byte 44", ctx[44], 0)
	}
	if !allZero(ctx[48:]) {
		return fail("reserved bytes [48:128]", fmt.Sprintf("%x", ctx[48:]), "zero")
	}
	if ctx[16]&0xc0 == 0x40 && ctx[21] == 0 {
		if binary.BigEndian.Uint32(ctx[28:32]) != 0 {
			return fail("action table definer", binary.BigEndian.Uint32(ctx[28:32]), "firmware trivial definer 0")
		}
		if binary.BigEndian.Uint32(ctx[44:48]) != 0 {
			return fail("action table miss", binary.BigEndian.Uint32(ctx[44:48]), 0)
		}
	}
	pd := binary.BigEndian.Uint32(ctx[16:20]) & 0xffffff
	key := resourceKey{0x800, pd}
	if !m.resources[key] {
		return fail("PD reference", pd, "allocated PD")
	}
	if m.resourceOwners[key] != uid {
		return fail(fmt.Sprintf("PD %d owner", pd), m.resourceOwners[key], uid)
	}
	defID := binary.BigEndian.Uint32(ctx[28:32])
	if defID != 0 {
		def := m.hwsLeaves[resourceKey{hwsDefiner, defID}]
		if def == nil {
			return fail("definer reference", defID, "allocated definer or firmware definer 0")
		}
		if def.owner != uid {
			return fail(fmt.Sprintf("definer %d owner", defID), def.owner, uid)
		}
	}
	for _, ref := range []struct {
		kind uint16
		at   int
		name string
	}{{hwsSTC, 32, "STC"}, {hwsSTE, 36, "STE"}} {
		id := binary.BigEndian.Uint32(ctx[ref.at:])
		obj := m.hwsLeaves[resourceKey{ref.kind, id}]
		if obj == nil {
			return fail(ref.name+" reference", id, "allocated resource")
		}
		if obj.owner != uid {
			return fail(fmt.Sprintf("%s %d owner", ref.name, id), obj.owner, uid)
		}
		if obj.count == 0 {
			return fail(fmt.Sprintf("%s %d allocation count", ref.name, id), 0, "> 0")
		}
		if id%obj.count != 0 {
			return fail(ref.name+" allocation base", id, fmt.Sprintf("aligned to %d slots", obj.count))
		}
		if obj.context[17] != ctx[25] {
			return fail(fmt.Sprintf("%s %d direction", ref.name, id), obj.context[17], ctx[25])
		}
	}
	steID := binary.BigEndian.Uint32(ctx[36:40])
	ste := m.hwsLeaves[resourceKey{hwsSTE, steID}]
	offset := binary.BigEndian.Uint32(ctx[40:44])
	count := uint32(1) << (ctx[22] + ctx[23])
	if offset%count != 0 {
		return fail("STE slice offset", offset, fmt.Sprintf("aligned to %d slots", count))
	}
	if offset >= ste.count || count > ste.count-offset {
		return fail("STE slice range", fmt.Sprintf("base=%d offset=%d count=%d", steID, offset, count), fmt.Sprintf("within %d allocated slots", ste.count))
	}
	miss := binary.BigEndian.Uint32(ctx[44:48])
	if miss != 0 {
		table := m.tables[miss]
		if table == nil {
			return fail("miss table reference", miss, "allocated table")
		}
		if table.owner != uid {
			return fail(fmt.Sprintf("miss table %d owner", miss), table.owner, uid)
		}
		if table.kind != hwsFlowTableKind(ctx[25]) {
			return fail(fmt.Sprintf("miss table %d kind", miss), table.kind, hwsFlowTableKind(ctx[25]))
		}
		if table.vport != 0 {
			return fail(fmt.Sprintf("miss table %d vport", miss), table.vport, 0)
		}
	}
	return nil
}

// RTC owns references to immutable allocation bases, PD, and its miss table.
func (m *Model) rtcReferences(kind uint16, id uint32) bool {
	if kind == hwsSTE && m.stcReferences(0x80, id, 1) {
		return true
	}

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
