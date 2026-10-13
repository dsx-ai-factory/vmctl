// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"fmt"
	"hash/crc32"
	"math/bits"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// OFED hws/send.h: control(16), GTA control(48), STE data(64). Only single
// hash-indexed SELECT tags, by-offset/hash-split slots, and default NOP slots
// plus DROP/local HIT execute.
// Storage is bounded by the shared STE allocation; no ICM addresses are exposed.
type hwsEntry struct {
	rtc     *hwsLeaf
	rtcID   uint32
	slot    uint32
	stc     *hwsLeaf
	offsets [5]uint32
	used    uint8
	flow    flowEntry
}

// OFED definer.c reverses DW0..5 into regular tag bytes20..0 and BYTE0..7
// into bytes31..24. Jumbo mask bytes and unknown masked parser fields fail.
func (m *Model) selectTag(def *hwsLeaf, match [512]byte) ([44]byte, error) {
	return m.selectTagFormat(def, match, 4)
}

// Internal keys retain the regular 32 bytes followed by the extra jumbo 12.
func (m *Model) selectTagFormatLegacy(def *hwsLeaf, match [512]byte, format byte) ([44]byte, error) {
	var tag [44]byte
	if def == nil {
		return tag, selectorError(nil, "definer missing")
	}
	if format != 4 && format != 5 {
		return tag, selectorError(def, "unsupported STE format", diagnostic.Field{Label: "STE format", Value: fmt.Sprint(format)})
	}
	if format == 4 && !allZero(def.context[84:96]) {
		return tag, selectorError(def, "jumbo tag mask is unsupported", diagnostic.Field{Label: "jumbo mask", Value: fmt.Sprintf("%x", def.context[84:96])}, diagnostic.Field{Label: "expected jumbo mask", Value: "000000000000000000000000"})
	}
	var hl [1024]byte
	// OFED definer.h: registers.register_c_0 is byte592; source_gvmi
	// is byte114, translated from vport through the queried VHCA identity.
	copy(hl[592:596], match[236:240])
	copy(hl[596:600], match[232:236]) // C1 follows C0 in OFED definer.h.
	copy(hl[584:588], match[228:232]) // C2
	copy(hl[588:592], match[224:228]) // C3
	copy(hl[576:580], match[220:224]) // C4
	copy(hl[580:584], match[216:220]) // C5
	copy(hl[568:572], match[212:216]) // C6
	copy(hl[572:576], match[208:212]) // C7
	if get(match[:], "fte_match_set_lyr_2_4", "ip_version") == 4 {
		copy(hl[256:260], match[44:48])
		copy(hl[260:264], match[60:64])
	} else if get(match[:], "fte_match_set_lyr_2_4", "ip_version") == 6 {
		copy(hl[272:288], match[48:64])
		copy(hl[304:320], match[32:48])
	}
	family := get(match[:], "fte_match_set_lyr_2_4", "ip_version")
	if family == 4 || family == 6 {
		// HWS eth_l3_outer starts at byte 56. Both IP families expose
		// traffic class (DSCP/ECN), TTL/hop limit, and protocol here.
		hl[57] = byte((get(match[:], "fte_match_set_lyr_2_4", "ip_dscp")<<2 | get(match[:], "fte_match_set_lyr_2_4", "ip_ecn")) & 0xff)
		hl[58] = byte(get(match[:], "fte_match_set_lyr_2_4", "ttl_hoplimit") & 0xff)
		hl[59] = byte(get(match[:], "fte_match_set_lyr_2_4", "ip_protocol") & 0xff)
	}
	switch get(match[:], "fte_match_set_lyr_2_4", "ip_protocol") {
	case 6:
		copy(hl[96:100], match[20:24])
	case 17:
		copy(hl[96:100], match[28:32])
	}
	// OFED definer.h overlays TCP sequence with ICMP DW1 at byte 376.
	// Only type/code (the high two sequence bytes for TCP) are supported.
	proto := get(match[:], "fte_match_set_lyr_2_4", "ip_protocol")
	switch {
	case (family == 4 || family == 6) && proto == 6:
		copy(hl[376:378], match[260:262])
	case family == 4 && proto == 1:
		hl[376] = byte(get(match[256:], "fte_match_set_misc3", "icmp_type") & 0xff)
		hl[377] = byte(get(match[256:], "fte_match_set_misc3", "icmp_code") & 0xff)
	case family == 6 && proto == 58:
		hl[376] = byte(get(match[256:], "fte_match_set_misc3", "icmpv6_type") & 0xff)
		hl[377] = byte(get(match[256:], "fte_match_set_misc3", "icmpv6_code") & 0xff)
	}
	gvmi, knownSource := m.sourceGVMI(uint16(get(match[64:], "fte_match_set_misc", "source_port") & 0xffff))
	binary.BigEndian.PutUint16(hl[114:116], gvmi)
	for _, f := range []struct {
		name     string
		at, size int
	}{{"dmac_47_16", 0, 4}, {"dmac_15_0", 4, 2}, {"ethertype", 6, 2}, {"smac_47_16", 32, 4}, {"smac_15_0", 36, 2}} {
		v := get(match[:], "fte_match_set_lyr_2_4", f.name)
		for i := f.size - 1; i >= 0; i-- {
			hl[f.at+i] = byte(v)
			v >>= 8
		}
	}
	for _, pair := range []struct{ matchAt, hlAt int }{{0, 0}, {128, 16}} {
		l3, bwc, extended := selectHeaderTypes(match[pair.matchAt : pair.matchAt+64])
		hl[pair.hlAt+9] = l3<<4 | bwc<<2
		hl[pair.hlAt+12] = extended << 4
	}
	// HWS definer.h eth_l2_outer: fragmented is HL8 bit4;
	// first VLAN qualifier is HL9 bits1:0 (NONE0, SVLAN1, CVLAN2).
	hl[8] = byte(get(match[:], "fte_match_set_lyr_2_4", "frag")&0xff) << 4
	if get(match[:], "fte_match_set_lyr_2_4", "svlan_tag") != 0 {
		hl[9] |= 1
	} else if get(match[:], "fte_match_set_lyr_2_4", "cvlan_tag") != 0 {
		hl[9] |= 2
	}
	selectors := [44]int{}
	for i, at := range []int{35, 34, 33, 32, 39, 38} {
		for j := 0; j < 4; j++ {
			selectors[(5-i)*4+j] = int(def.context[at])*4 + j
		}
	}
	for i, at := range []int{51, 50, 49, 48, 55, 54, 53, 52} {
		selectors[31-i] = int(def.context[at])
	}
	if format == 5 {
		for i, at := range []int{43, 36, 37} {
			for j := 0; j < 4; j++ {
				selectors[32+i*4+j] = int(def.context[at])*4 + j
			}
		}
	}
	for i, src := range selectors {
		maskAt := 96 + i
		if i >= 32 {
			if format == 4 {
				continue
			}
			maskAt = 84 + i - 32
		}
		mask := def.context[maskAt]
		if mask == 0 {
			continue
		}
		if src >= 114 && src < 116 && !knownSource {
			return tag, selectorError(def, "source vport has no GVMI mapping", diagnostic.Field{Label: "source vport", Value: fmt.Sprint(uint16(get(match[64:], "fte_match_set_misc", "source_port") & 0xffff))}, diagnostic.Field{Label: "selector tag byte", Value: fmt.Sprint(i)}, diagnostic.Field{Label: "parser byte offset", Value: fmt.Sprint(src)}, diagnostic.Field{Label: "selector mask", Value: fmt.Sprintf("%#02x", mask)})
		}
		allowed := selectorMask(src)
		if mask & ^allowed != 0 {
			return tag, selectorError(def, "parser field or mask is unsupported", diagnostic.Field{Label: "selector tag byte", Value: fmt.Sprint(i)}, diagnostic.Field{Label: "parser byte offset", Value: fmt.Sprint(src)}, diagnostic.Field{Label: "selector mask", Value: fmt.Sprintf("%#02x", mask)}, diagnostic.Field{Label: "supported mask", Value: fmt.Sprintf("%#02x", allowed)})
		}
		tag[i] = hl[src] & mask
	}
	return tag, nil
}

// selectorMask describes implemented parser bits; zero denotes an unsupported
// byte. This is a mapping query, not a fallible validation operation.
func selectorMask(src int) byte {
	switch {
	case src == 8:
		return 0x10
	case src == 9:
		return 0x3f
	case src == 25:
		return 0x3c
	case src == 12 || src == 28:
		return 0xf0
	case src == 376 || src == 377 || src < 8 || src >= 57 && src <= 59 || src >= 32 && src < 38 || src >= 96 && src < 100 || src >= 256 && src < 264 || src >= 272 && src < 288 || src >= 304 && src < 320 || src >= 568 && src < 600 || src >= 114 && src < 116:
		return 0xff
	default:
		return 0
	}
}

// Primary HWS definer.h eth_l2 layout and definer.c ptype conversion:
// L3 family and backward-compatible L4 are distinct from extended L4.
// Live vendor RTC5 tags confirm ESP BWC3/extended0 and ICMP BWC0/extended3.
// AH and unsupported protocols retain unknown L4 classification.
func selectHeaderTypes(header []byte) (l3, bwc, extended byte) {
	switch get(header, "fte_match_set_lyr_2_4", "ip_version") {
	case 4:
		l3 = 1
	case 6:
		l3 = 2
	default:
		return
	}
	if get(header, "fte_match_set_lyr_2_4", "frag") != 0 {
		return
	}
	switch get(header, "fte_match_set_lyr_2_4", "ip_protocol") {
	case 6:
		bwc, extended = 1, 1
	case 17:
		bwc, extended = 2, 2
	case 50:
		bwc = 3
	case 1:
		if l3 == 1 {
			extended = 3
		}
	case 58:
		if l3 == 2 {
			extended = 3
		}

	}
	return
}

// Defer mutation until CQ ownership publication, so a failed CQ DMA cannot
// install a rule without consuming its WQE. No guest DMA occurs in commit.
func (m *Model) prepareGTA(sq *nicObject, w []byte) (func(), error) {
	if len(w) != 128 || !allZero(w[40:64]) || !allZero(w[68:80]) {
		return nil, gtaValidationError(sq.owner, w, "invalid WQE length or reserved fields")
	}
	if m.ResourceTraceAll && m.ResourceTrace != nil {
		m.ResourceTrace("mlx5 gta-program uid=%d wqe=%x", sq.owner, w)
	}
	opIndex := binary.BigEndian.Uint32(w[16:20])
	op, index := opIndex>>28, opIndex&0xfffffff
	if op > 1 {
		return nil, gtaValidationError(sq.owner, w, "unsupported GTA opcode")
	}
	rtc := m.hwsLeaves[resourceKey{hwsRTC, binary.BigEndian.Uint32(w[12:16])}]
	if rtc == nil || rtc.owner != sq.owner || binary.BigEndian.Uint32(rtc.context[16:20])&0xffffff != get32(sq.context[48:], "wq", "pd") {
		return nil, gtaValidationError(sq.owner, w, "RTC missing, owned by another UID, or bound to a different PD")
	}
	if err := m.validateRTC(sq.owner, rtc.context[:]); err != nil {
		return nil, fmt.Errorf("prepare GTA RTC id=%d owner=%d: %w", binary.BigEndian.Uint32(w[12:16]), sq.owner, err)
	}
	def := m.rtcDefiner(rtc.owner, binary.BigEndian.Uint32(rtc.context[28:32]))
	var validationMatch [512]byte
	set(validationMatch[64:], "fte_match_set_misc", "source_port", uint64(m.managerVport()))
	if _, err := m.selectTagFormat(def, validationMatch, rtc.context[24]); err != nil {
		return nil, fmt.Errorf("prepare GTA RTC=%d definer=%d owner=%d\n  RTC descriptor: %x\n  WQE control and actions: %x\n  selector error: %w", binary.BigEndian.Uint32(w[12:16]), binary.BigEndian.Uint32(rtc.context[28:32]), sq.owner, rtc.context[:], w[:96], err)
	}
	var key [44]byte
	for i := 0; i < 32; i++ {
		key[i] = w[96+i] & def.context[96+i]
	}
	jumbo := rtc.context[24] == 5
	if jumbo {
		for i := 0; i < 12; i++ {
			key[32+i] = w[84+i] & def.context[84+i]
		}
	}
	ste := m.hwsLeaves[resourceKey{hwsSTE, binary.BigEndian.Uint32(rtc.context[36:40])}]
	direct := rtc.context[16]&0xc0 == 0x40
	start := binary.BigEndian.Uint32(rtc.context[40:44])
	count := uint32(1) << (rtc.context[22] + rtc.context[23])
	if direct && index >= count || !direct && index != 0 {
		return nil, gtaValidationError(sq.owner, w, "invalid table index")
	}
	old := rtc.entries[key]
	if direct {
		old = rtc.indexed[index]
		// An overlapping RTC must not replace storage owned by another graph.
		if occupied := ste.slots[start+index]; occupied != nil && occupied != old {
			return nil, gtaValidationError(sq.owner, w, "STE slot belongs to another RTC")
		}
	}
	if op != 0 {
		if !allZero(w[20:40]) || !allZero(w[64:68]) || !allZero(w[80:84]) || !jumbo && !allZero(w[84:96]) || old == nil {
			return nil, gtaValidationError(sq.owner, w, "invalid delete descriptor or missing entry")
		}
		return func() {
			m.untrackHWSRQT(old)
			m.untrackSTC(old)
			if direct {
				delete(rtc.indexed, index)
			} else {
				delete(rtc.entries, key)
			}
			delete(ste.slots, old.slot)
		}, nil
	}
	stc := m.hwsLeaves[resourceKey{hwsSTC, binary.BigEndian.Uint32(rtc.context[32:36])}]
	entry := &hwsEntry{stc: stc, rtc: rtc, rtcID: binary.BigEndian.Uint32(w[12:16])}
	entry.flow.reparse = rtc.context[16]&0x30 == 0x10
	combo := binary.BigEndian.Uint32(w[20:24]) >> 29
	for i, pos := range []byte{0, 3, 5, 6, 7} {
		if jumbo && i >= 2 {
			if !allZero(w[28:40]) {
				return nil, gtaValidationError(sq.owner, w, "jumbo STE has inline action indices")
			}
			break
		}
		if i == 4 && (entry.flow.etherType != nil || entry.flow.metadata != nil || entry.flow.pattern != nil || entry.flow.headerInsert != nil || entry.flow.meter != nil) {
			if !allZero(w[36:40]) {
				return nil, gtaValidationError(sq.owner, w, "DW7 must be zero for combined edit")
			}
			continue // SET consumes DW6+DW7; there is no DW7 STC.
		}
		offset := binary.BigEndian.Uint32(w[20+i*4 : 24+i*4])
		if i == 0 {
			if jumbo && combo != 1 || !jumbo && combo != 4 && combo != 3 {
				return nil, gtaValidationError(sq.owner, w, "unsupported action combination")
			}
			offset &= (1 << 29) - 1
		}
		if offset >= stc.count {
			return nil, gtaValidationError(sq.owner, w, "STC offset exceeds allocation")
		}
		ctx, ok := stc.actions[offset]
		if !ok || ctx[18] != pos || ctx[17] != rtc.context[25] {
			return nil, gtaValidationError(sq.owner, w, "STC action missing or position/direction mismatch")
		}
		entry.offsets[i] = offset
		entry.used |= 1 << i
		if i == 0 && ctx[19] == 0x14 {
			// action.c setter_ctrl_ctr supplies a counter offset in STE DW0.
			// It is relative to the STC's counter ID, within the same bulk.
			if rtc.context[25] == 0 {
				return nil, gtaValidationError(sq.owner, w, "NIC_RX counter action unsupported")
			} // RX accounting is not implemented here.
			target := binary.BigEndian.Uint32(ctx[32:36])
			base := m.flowCounters[target]
			delta := binary.BigEndian.Uint32(w[64:68])
			if base == nil || base.owner != rtc.owner || target < base.base || target-base.base >= base.count || delta >= base.count-(target-base.base) {
				return nil, gtaValidationError(sq.owner, w, "counter base, owner, or offset invalid")
			}
			counter := m.flowCounters[target+delta]
			pd := binary.BigEndian.Uint32(rtc.context[16:20]) & 0xffffff
			if counter == nil || counter.owner != rtc.owner || counter.base != base.base || counter.pd != 0 && counter.pd != pd {
				return nil, gtaValidationError(sq.owner, w, "selected counter owner, allocation, or PD mismatch")
			}
			entry.flow.counter = target + delta
			continue
		}
		if i == 2 && ctx[19] == 0x0c {
			value := binary.BigEndian.Uint32(w[84:88])
			if value > 0xffffff || (rtc.context[25] != 0 && rtc.context[25] != 0xa) {
				return nil, gtaValidationError(sq.owner, w, "flow tag value or direction unsupported")
			}
			entry.flow.tag = &value
			continue
		}
		if i == 3 && ctx[19] == 0x12 {
			base := binary.BigEndian.Uint32(ctx[32:36])
			offset := binary.BigEndian.Uint32(w[88:92])
			control := binary.BigEndian.Uint32(w[92:96])
			// The supported a3 profile is color-blind: its GREEN start color
			// overrides the rule input before token policing. Vendor core-meter
			// entries use RED input; YELLOW/UNDEFINED remain unsupported.
			object := m.meters[base]
			if ctx[36] != 0x52 || rtc.context[25] != 0xa && rtc.context[25] != 0xb && rtc.context[25] != 0xc || object == nil || object.owner != rtc.owner || object.pd != binary.BigEndian.Uint32(rtc.context[16:20])&0xffffff || offset > 0xffffff || uint64(base-object.base)+uint64(offset) >= uint64(object.count) || control>>1 != 0 && control>>1 != 2 {
				return nil, gtaValidationError(sq.owner, w, "meter descriptor, owner, PD, offset, or color invalid")
			}
			selected := m.meters[base+offset]
			if selected == nil || selected.owner != rtc.owner || selected.pd != object.pd || selected.base != object.base {
				return nil, gtaValidationError(sq.owner, w, "selected meter owner, PD, or allocation mismatch")
			}
			// Primary DPDK HWS color matchers consume low0xff and share
			// upper24 with meter IDs (flow_dv_translate_item_meter_color).
			// This is the proven consumer contract, not a raw PRM write-mask quote.
			entry.flow.meter = &meterAction{id: base + offset, index: byte(control & 1), register: 5, colorMask: 0xff}
			continue
		}
		if i == 3 && ctx[19] == 0x0b {
			aid := binary.BigEndian.Uint32(ctx[36:40])
			offset := binary.BigEndian.Uint32(w[92:96])
			pd := binary.BigEndian.Uint32(rtc.context[16:20]) & 0xffffff
			if !m.validHeaderInsertBinding(rtc.owner, aid, offset, &pd) {
				return nil, gtaValidationError(sq.owner, w, "header insertion argument binding invalid")
			}
			arg := m.hwsLeaves[resourceKey{hwsARG, aid}]
			entry.flow.headerInsert = &headerInsertEdit{argument: arg, offset: (aid%arg.count + offset) * 64}
			entry.flow.reparse = entry.flow.reparse || ctx[16] == 2
			continue
		}
		if i == 3 && ctx[19] == 0x0e {
			pid, aid := binary.BigEndian.Uint32(ctx[32:36]), binary.BigEndian.Uint32(ctx[36:40])
			argOffset := binary.BigEndian.Uint32(w[92:96])
			pd := binary.BigEndian.Uint32(rtc.context[16:20]) & 0xffffff
			if !m.validPatternBinding(rtc.owner, pid, aid, argOffset, &pd) {
				return nil, gtaValidationError(sq.owner, w, "modify-header pattern binding invalid")
			}
			arg := m.hwsLeaves[resourceKey{hwsARG, aid}]
			entry.flow.pattern = &patternEdit{pattern: m.hwsLeaves[resourceKey{hwsPattern, pid}], argument: arg, offset: (aid%arg.count + argOffset) * 64}
			entry.flow.reparse = entry.flow.reparse || ctx[16] == 2
			continue
		}
		if i == 3 && (ctx[19] == 6 || ctx[19] == 5) {
			value := binary.BigEndian.Uint32(w[92:96])
			if ctx[19] == 6 && binary.BigEndian.Uint16(ctx[32:34]) == 0x1003 {
				if value > 0xffff {
					return nil, gtaValidationError(sq.owner, w, "EtherType exceeds 16 bits")
				}
				entry.flow.etherType = &etherTypeEdit{value: uint16(value), reparse: ctx[16] == 2}
			} else {
				action := append([]byte(nil), ctx[32:40]...)
				if ctx[19] == 6 {
					// Inline SET takes its value from STE DW7, including zero.
					// Public action.c setter_modify_header supplies even shared
					// constants there. Vendor inline SET (type 33) uses the runtime
					// setter; its mirror template 10560000ffffffff supplies
					// indices 0..15.
					// This supersedes the earlier descriptor-constant inference;
					// the stored STC stays unchanged. DW6 remains reserved below.
					binary.BigEndian.PutUint32(action[4:], value)
				} else if value != 0 {
					return nil, gtaValidationError(sq.owner, w, "COPY action requires zero inline value")
				}
				decoded, ok := parseHWSMetadataAction(action)
				if !ok || decoded.fromHashResult && (!direct || rtc.context[21] == 0) {
					return nil, gtaValidationError(sq.owner, w, "metadata action unsupported for this lookup mode")
				}
				entry.flow.metadata = &decoded
				entry.flow.reparse = entry.flow.reparse || ctx[16] == 2
			}
			continue
		}
		if i != 1 {
			if ctx[19] != 0 {
				return nil, gtaValidationError(sq.owner, w, "non-NOP action in unsupported position")
			}
			continue
		}
		switch ctx[19] {
		case 0x80:
			target := binary.BigEndian.Uint32(ctx[32:36])
			if err := m.validateActionSTEJump(rtc.owner, rtc.context[25], 3, ctx[32:48]); err != nil {
				return nil, fmt.Errorf("GTA jump: %w", err)
			}
			encoded := binary.BigEndian.Uint32(w[80:84])
			pool := m.hwsLeaves[resourceKey{hwsSTE, target}]
			if encoded&63 != 0 || encoded>>6 >= pool.count {
				return nil, gtaValidationError(sq.owner, w, "action STE index must be 64-byte aligned and within allocation")
			}
			entry.flow.actionSTE = &actionSTEJump{base: target, index: encoded >> 6, pool: pool, pd: binary.BigEndian.Uint32(rtc.context[16:20]) & 0xffffff}
			entry.flow.action = 4
		case 0x82, 0x87:
			target := binary.BigEndian.Uint32(ctx[32:36])
			table := m.tables[target]
			if table == nil || (table.owner != rtc.owner && !m.sharedAnchorTarget(rtc.owner, table)) || table.kind != hwsFlowTableKind(rtc.context[25]) || table.vport != 0 {
				return nil, gtaValidationError(sq.owner, w, "destination table missing or owner/kind/vport mismatch")
			}
			if ctx[19] == 0x87 {
				if (rtc.context[25] != 0xa && rtc.context[25] != 0xb && rtc.context[25] != 0xc) || table.owner != rtc.owner || table.kind != 4 || !table.rtc {
					return nil, gtaValidationError(sq.owner, w, "FDB_RX destination requires an owned FDB RTC table")
				}
				entry.flow.fdbRX = true
			}
			entry.flow.action, entry.flow.kind, entry.flow.destination = 4, 1, target
		case 0x81:
			target := binary.BigEndian.Uint32(ctx[32:36])
			tir := m.objects[resourceKey{0x900, target}]
			if (rtc.context[25] != 0 && rtc.context[25] != 0xa) || tir == nil || tir.owner != rtc.owner {
				return nil, gtaValidationError(sq.owner, w, "TIR missing or owner/direction mismatch")
			}
			if !m.tirReceiveOwned(tir, rtc.owner, binary.BigEndian.Uint32(rtc.context[16:20])&0xffffff, true) {
				return nil, gtaValidationError(sq.owner, w, "TIR receive binding invalid")
			}
			entry.flow.action, entry.flow.kind, entry.flow.destination = 4, 2, target
		case 0x84:
			switch rtc.context[25] {
			case 1:
				entry.flow.action = 1 // Native NIC_TX ALLOW continues to wire.
			case 0:
				entry.flow.action = 2 // Native NIC_RX terminal drop.
			case 0xa, 0xb, 0xc:
				// Experimental nv_hws MISS compatibility; see hws_stc.go.
				entry.flow.action = 4
				entry.flow.destination = uint32(m.managerVport())
			default:
				return nil, gtaValidationError(sq.owner, w, "unsupported MISS direction")
			}
		case 0x83:
			entry.flow.action = 2
		case 0x85, 0x86:
			if !m.validSTCDestination(ctx[19], ctx[32:48]) {
				return nil, gtaValidationError(sq.owner, w, "destination descriptor invalid")
			}
			entry.flow.action = 4
			entry.flow.destination = uint32(binary.BigEndian.Uint16(ctx[34:36]))
			if ctx[19] == 0x86 {
				entry.flow.destination = 0xffff
			}
		default:
			return nil, gtaValidationError(sq.owner, w, "unsupported terminal action")
		}
	}
	if entry.flow.actionSTE == nil && !allZero(w[80:84]) {
		return nil, gtaValidationError(sq.owner, w, "HIT offset supplied without action STE jump")
	}
	if entry.flow.counter != 0 {
		entry.flow.action |= 8 // HIT decoding above must not erase COUNTER.
	} else if !allZero(w[64:68]) {
		return nil, gtaValidationError(sq.owner, w, "counter data supplied without counter action")
	}
	if !jumbo && entry.flow.tag == nil && !allZero(w[84:88]) {
		return nil, gtaValidationError(sq.owner, w, "tag data supplied without tag action")
	}
	edited := entry.flow.etherType != nil || entry.flow.metadata != nil || entry.flow.pattern != nil || entry.flow.headerInsert != nil || entry.flow.meter != nil
	if !jumbo && (entry.flow.meter == nil && !allZero(w[88:92]) || edited && combo != 3 || !edited && (combo != 4 || !allZero(w[92:96]))) {
		return nil, gtaValidationError(sq.owner, w, "inline action fields or combination mismatch")
	}
	if direct {
		entry.slot = start + index
	} else if old != nil {
		entry.slot = old.slot
	} else {
		start := binary.BigEndian.Uint32(rtc.context[40:44])
		end := start + (uint32(1) << (rtc.context[22] + rtc.context[23]))
		entry.slot = end
		for slot := start; slot < end; slot++ {
			if ste.slots[slot] == nil {
				entry.slot = slot
				break
			}
		}
		if entry.slot == end {
			return nil, gtaValidationError(sq.owner, w, "STE allocation has no free slot")
		}
	}
	return func() {
		m.untrackHWSRQT(old)
		m.untrackSTC(old)
		m.trackHWSRQT(entry)
		m.trackSTC(entry)
		if rtc.entries == nil {
			rtc.entries = make(map[[44]byte]*hwsEntry)
		}
		if ste.slots == nil {
			ste.slots = make(map[uint32]*hwsEntry)
		}
		if direct {
			if rtc.indexed == nil {
				rtc.indexed = make(map[uint32]*hwsEntry)
			}
			rtc.indexed[index] = entry
		} else {
			rtc.entries[key] = entry
		}
		ste.slots[entry.slot] = entry
	}, nil
}
func (m *Model) activeSTC(stc *hwsLeaf, offset uint32) bool {
	return m.activeSTCUsage != nil && m.activeSTCUsage.Active(stcTarget{stc, offset})
}
func (m *Model) rtcMatch(ft *flowTable, match [512]byte) (*flowEntry, uint32, error) {
	hit, miss, _, err := m.rtcMatchHash(ft, match)
	return hit, miss, err
}
func (m *Model) rtcMatchHash(ft *flowTable, match [512]byte) (*flowEntry, uint32, uint32, error) {
	return m.rtcMatchHashDirection(ft, match, false)
}
func (m *Model) rtcMatchHashDirection(ft *flowTable, match [512]byte, forceRX bool) (*flowEntry, uint32, uint32, error) {
	slot := 1
	if forceRX || ft.kind == 0 || ft.kind == 1 || get(match[64:], "fte_match_set_misc", "source_port") == 0xffff {
		slot = 0
	}
	id := ft.rtcs[slot]
	if id == 0 {
		return nil, 0, 0, nil
	} // An unbound slot follows the FT miss.
	rtc := m.hwsLeaves[resourceKey{hwsRTC, id}]
	fail := func(condition string) error {
		return fmt.Errorf("lookup RTC=%d owner=%d: %w", id, ft.owner, selectorError(nil, condition))
	}
	if rtc == nil {
		return nil, 0, 0, fail("RTC missing or retired")
	}
	if rtc.context[16]&0xc0 == 0x40 && rtc.context[21] == 0 {
		return nil, 0, 0, fail("indexed action RTC cannot be used for hash lookup")
	}
	if m.hwsLeaves[resourceKey{hwsSTC, binary.BigEndian.Uint32(rtc.context[32:36])}] == nil || m.hwsLeaves[resourceKey{hwsSTE, binary.BigEndian.Uint32(rtc.context[36:40])}] == nil {
		return nil, 0, 0, fail("RTC steering allocation missing or retired")
	}
	did := binary.BigEndian.Uint32(rtc.context[28:32])
	def := m.rtcDefiner(rtc.owner, did)
	tag, err := m.selectTagFormat(def, match, rtc.context[24])
	if err != nil {
		return nil, 0, 0, fmt.Errorf("lookup RTC=%d definer=%d owner=%d: %w", id, did, rtc.owner, err)
	}
	hash := m.hashTag(tag, rtc.context[24])
	entry := rtc.entries[tag]
	if rtc.context[16]&0xc0 == 0x40 {
		entry = rtc.indexed[hash&((uint32(1)<<rtc.context[23])-1)]
	}
	if entry != nil {
		return &entry.flow, 0, hash, nil
	}
	return nil, binary.BigEndian.Uint32(rtc.context[44:48]), 0, nil
}

func selectorError(def *hwsLeaf, condition string, fields ...diagnostic.Field) error {
	all := []diagnostic.Field{{Label: "rejected condition", Value: condition}}
	if def != nil {
		all = append(all, diagnostic.Field{Label: "owner UID", Value: fmt.Sprint(def.owner)})
	}
	all = append(all, fields...)
	if def != nil {
		all = append(all, diagnostic.Field{Label: "definer descriptor", Value: fmt.Sprintf("%x", def.context[:])})
	}
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 selector validation failed", Fields: all}
}

// OFED hws/vport.c: uplink GVMI is zero; manager uses its own VHCA;
// other functions use QUERY_HCA_CAP(other_function). Match the identities
// returned by our command path rather than treating a vport number as GVMI.
func (m *Model) sourceGVMI(port uint16) (uint16, bool) {
	if port == 0xffff {
		return 0, true
	}
	if port == m.managerVport() {
		return uint16(get(m.caps[:], "cmd_hca_cap", "vhca_id") & 0xffff), true
	}
	if sf := m.sfFor(port); sf != nil && sf.model != nil && sf.state != sfInvalid {
		return uint16(get(sf.model.caps[:], "cmd_hca_cap", "vhca_id") & 0xffff), true
	}
	if m.embedded && m.hostFunctions != nil && port <= m.hostFunctions.total {
		return port + 1, true
	}
	return 0, false
}

// DPDK mlx5dr_crc32_calc starts reflected IEEE CRC at zero without a final
// XOR, then converts the CRC bytes from big endian. rule_hash_calculate masks
// this value to the table's row count. Keep this distinct from Go's standard
// checksum initial/final complements.
func hwsTagHash(tag [44]byte) uint32 {
	return hwsTagHashFormat(tag, 4)
}

func hwsTagHashFormat(tag [44]byte, format byte) uint32 {
	return hwsTagHashBytes(&tag, format)
}

func hwsTagHashBytes(tag *[44]byte, format byte) uint32 {
	crc := ^uint32(0)
	if format == 5 {
		// Jumbo wire order places the additional DW selectors before the
		// regular tag. Preserve regular hashing without trailing zero bytes.
		crc = crc32.Update(crc, crc32.IEEETable, tag[32:])
	}
	return bits.ReverseBytes32(^crc32.Update(crc, crc32.IEEETable, tag[:32]))
}

func gtaValidationError(uid uint16, w []byte, condition string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 GTA validation failed", Fields: []diagnostic.Field{
		{Label: "owner UID", Value: fmt.Sprint(uid)}, {Label: "rejected condition", Value: condition},
		{Label: "WQE length", Value: fmt.Sprint(len(w))}, {Label: "control and action descriptors", Value: fmt.Sprintf("%x", w[:min(len(w), 96)])},
	}}
}

// CRC32 uses an indirect architecture-specific implementation. Reuse model-owned
// scratch so its conservative escape analysis does not allocate a tag per lookup.
// Hashing is synchronous on the model event thread and never retains the bytes.
func (m *Model) hashTag(tag [44]byte, format byte) uint32 {
	m.hwsHashScratch = tag
	return hwsTagHashBytes(&m.hwsHashScratch, format)
}
