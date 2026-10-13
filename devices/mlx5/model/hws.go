// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"fmt"
)

const (
	hwsDefiner     = 0x18
	hwsSTE         = 0x42
	hwsSTC         = 0x40
	hwsLeafLimit   = 256 // Per-type slots, not merely allocation descriptors.
	hwsSTEAllocLog = 16  // Vendor hash matcher row14 + column2.
	hwsSTECountLog = 19  // Shared budget: native vendor matchers plus indexed action tables.
	hwsSTELimit    = 1 << hwsSTECountLog
	hwsSTCAllocLog = 10 // Fixed-size vendor action pools need more than 128 slots.
	hwsSTCCountLog = 13 // Shared occupied slots across owners and table domains.
	hwsSTCLimit    = 1 << hwsSTCCountLog
)

// hwsLeaf owns a hardware-steering allocation descriptor and, for STC,
// independently replaceable action descriptors. RTC entries programmed through
// GTA WQEs occupy shared STE slots. HWS capability bits remain disabled.
// Layouts: OFED steering/hws/prm.h mlx5_ifc_{ste,stc,definer}_bits and
// mlx5_ifc.h general_obj_in_cmd_hdr. IDs are object IDs, never ICM addresses.
type hwsLeaf struct {
	tagPlans [2]*hwsTagPlan
	owner    uint16
	count    uint32
	context  [128]byte
	argData  []byte
	pattern  [][8]byte
	actions  map[uint32][128]byte
	entries  map[[44]byte]*hwsEntry
	indexed  map[uint32]*hwsEntry
	slots    map[uint32]*hwsEntry
}

func hwsLeafType(kind uint16) bool {
	return kind == hwsPattern || kind == hwsARG || kind == hwsDefiner || kind == hwsSTE || kind == hwsSTC || kind == hwsRTC
}

func validHWSLeaf(kind uint16, ctx []byte) bool {
	switch kind {
	case hwsSTE, hwsSTC:
		return allZero(ctx[:17]) && (ctx[17] == 0 || ctx[17] == 1 || ctx[17] == 0xa || ctx[17] == 0xb || ctx[17] == 0xc) && allZero(ctx[18:])
	case hwsDefiner:
		// SELECT format has nine DW selectors, eight byte selectors and a 44-byte
		// mask. The preceding 20-byte control region is not supported. Selectors
		// are opaque eight-bit parser offsets; execution/field interpretation is a
		// later interface, not an excuse to advertise matching support here.
		return allZero(ctx[:18]) && binary.BigEndian.Uint16(ctx[18:20]) == 61 &&
			allZero(ctx[20:32]) && allZero(ctx[40:43]) && allZero(ctx[44:48]) && allZero(ctx[56:84])
	}
	return false
}

func (m *Model) hwsLeafCommand(op uint16, in, out []byte) error {
	if len(in) < 16 {
		m.resourceFailure(out, 0x50)
		return nil
	}
	if len(out) < 16 {
		m.resourceFailure(out, 0x51)
		return nil
	}
	if !m.initialized {
		m.resourceFailure(out, 4)
		return nil
	}
	uid, owned := m.steeringOwner(in)
	kind := binary.BigEndian.Uint16(in[6:8])
	if !owned || !m.sfSupported || m.switchID == 0 || !allZero(in[4:6]) {
		m.resourceFailure(out, 3)
		return nil
	}
	if !hwsLeafType(kind) {
		m.resourceFailure(out, 2)
		return nil
	}
	if kind == hwsPattern {
		return m.patternCommand(op, uid, in, out)
	}
	if kind == hwsARG {
		return m.argCommand(op, uid, in, out)
	}
	id := binary.BigEndian.Uint32(in[8:12])
	if op == 0xa00 {
		maxLog := byte(7)
		if kind == hwsSTE {
			maxLog = hwsSTEAllocLog
		} else if kind == hwsSTC {
			maxLog = hwsSTCAllocLog
		}
		if len(in) != 144 || id != 0 || in[12] > maxLog || !allZero(in[13:16]) || (kind == hwsDefiner || kind == hwsRTC) && in[12] != 0 || kind != hwsRTC && !validHWSLeaf(kind, in[16:]) {
			m.resourceFailure(out, 3)
			return nil
		}
		if kind == hwsRTC {
			if err := m.validateRTC(uid, in[16:]); err != nil {
				m.traceValidationError(fmt.Errorf("create RTC uid=%d: %w", uid, err))
				m.resourceFailure(out, 3)
				return nil
			}
		}
		count := uint32(1) << in[12]
		// Resource capacity is occupied slots, not the highest object ID.
		// OFED pool.c allocates original+mirror ranges: reserving ID zero
		// must not consume a whole aligned range from that capacity.
		used := uint32(0)
		for key := range m.hwsLeaves {
			if key.kind == kind {
				used++
			}
		}
		for key := range m.retiredSlots {
			if key.kind == kind {
				used++
			}
		}
		limit := uint32(hwsLeafLimit)
		if kind == hwsSTE {
			limit = hwsSTELimit
		}
		if kind == hwsSTC {
			limit = hwsSTCLimit
		}
		if used > limit || count > limit-used {
			m.resourceFailure(out, 0xf)
			return nil
		}
		// Search a bounded sparse namespace. IDs remain aligned and cannot
		// alias another allocation; fragmentation can still exhaust a range.
		// STE allocations are at most64K with a bounded sparse namespace; all
		// other types have smaller bounds. Packet entries remain sparse.
		for base := count; base <= 2*limit+1-count; base += count {
			free := true
			for n := uint32(0); n < count; n++ {
				if m.hwsLeaves[resourceKey{kind, base + n}] != nil || m.retiredSlots[resourceKey{kind, base + n}] {
					free = false
					break
				}
			}
			if !free {
				continue
			}
			leaf := &hwsLeaf{owner: uid, count: count}
			if kind == hwsSTC {
				leaf.actions = make(map[uint32][128]byte)
			}
			copy(leaf.context[:], in[16:])
			if kind == hwsDefiner {
				leaf.tagPlans[0] = compileTagPlan(leaf.context, 4)
				leaf.tagPlans[1] = compileTagPlan(leaf.context, 5)
			}
			for n := uint32(0); n < count; n++ {
				m.hwsLeaves[resourceKey{kind, base + n}] = leaf
			}
			binary.BigEndian.PutUint32(out[8:12], base)
			return nil
		}
		m.resourceFailure(out, 0xf)
		return nil
	}
	leaf := m.hwsLeaves[resourceKey{kind, id}]
	if leaf == nil {
		m.resourceFailure(out, 5)
		return nil
	}
	if leaf.owner != uid {
		m.resourceFailure(out, 3)
		return nil
	}
	// Commands address allocation bases, not interior IDs. An offset is valid
	// only for a query within that allocation; aliases are never accepted.
	if id%leaf.count != 0 {
		m.resourceFailure(out, 3)
		return nil
	}
	offset := binary.BigEndian.Uint32(in[12:16])
	switch op {
	case 0xa01:
		if kind == hwsSTC {
			return m.modifySTC(leaf, offset, in, out)
		}
		m.resourceFailure(out, 2) // Immutable descriptors; no fake-success modify selectors.
	case 0xa02:
		if len(in) != 16 || offset >= leaf.count {
			m.resourceFailure(out, 3)
			return nil
		}
		if len(out) < 144 {
			m.resourceFailure(out, 0x51)
			return nil
		}
		copy(out[16:144], leaf.context[:])
		if action, ok := leaf.actions[offset]; ok {
			copy(out[16:144], action[:])
		}
	case 0xa03:
		if len(in) != 16 || offset != 0 {
			m.resourceFailure(out, 3)
			return nil
		}
		// Kernel HWS matcher teardown disconnects the matcher, then destroys
		// its RTC (hws/matcher.c, hws_matcher_destroy_and_disconnect).
		// Programmed entries belong to that RTC, not independent firmware
		// objects requiring individual deletion after it is disconnected.
		if uid != 0 && uid != sharedSteeringUID {
			m.retireHWS(kind, id, leaf)
			return nil
		}
		if m.rtcReferences(kind, id) {
			m.resourceFailure(out, 6)
			return nil
		}
		if kind == hwsRTC {
			for _, entry := range leaf.entries {
				m.untrackHWSRQT(entry)
				m.untrackSTC(entry)
			}
			for _, entry := range leaf.indexed {
				m.untrackHWSRQT(entry)
				m.untrackSTC(entry)
			}
			ste := m.hwsLeaves[resourceKey{hwsSTE, binary.BigEndian.Uint32(leaf.context[36:40])}]
			if ste != nil {
				for _, entry := range leaf.entries {
					if ste.slots[entry.slot] == entry {
						delete(ste.slots, entry.slot)
					}
				}
				for _, entry := range leaf.indexed {
					if ste.slots[entry.slot] == entry {
						delete(ste.slots, entry.slot)
					}
				}
			}
		}
		for n := uint32(0); n < leaf.count; n++ {
			delete(m.hwsLeaves, resourceKey{kind, id + n})
		}
	default:
		m.resourceFailure(out, 2)
	}
	return nil
}
