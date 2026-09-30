// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"slices"
)

type flowTable struct {
	kind    byte
	context []byte
	groups  map[uint32]*flowGroup
	entries map[uint32]*flowEntry
	indices []uint32
}
type flowGroup struct {
	start, end uint32
	mask       []byte
	// words holds the byte offset of every 8-byte span of mask that is not
	// all zero, computed once when the group is created. A rule typically
	// matches a handful of header fields out of the 512-byte match_criteria,
	// so this lets the per-packet lookup visit only the spans that can ever
	// affect the result instead of scanning the whole mask on every match.
	words []int
}

// significantWords returns the byte offset of every 8-byte span of mask that
// is not all zero. mask is always 512 bytes (match_criteria's fixed wire
// width), so this never leaves a partial trailing span unexamined.
func significantWords(mask []byte) []int {
	var words []int
	for i := 0; i+8 <= len(mask); i += 8 {
		if binary.BigEndian.Uint64(mask[i:i+8]) != 0 {
			words = append(words, i)
		}
	}
	return words
}

type flowEntry struct {
	meter       *meterAction
	counter     uint32
	group       uint32
	value       []byte
	action      uint64
	destination uint32
	flowTag     uint32
	kind        byte
}

var flowCommands = map[uint16]int{0x92f: 64, 0x930: 64, 0x931: 64, 0x933: 1024, 0x934: 64, 0x936: 832, 0x938: 64, 0x93c: 64}

func (m *Model) flowCommand(op uint16, in, out []byte) error {
	if len(in) < flowCommands[op] {
		out[0] = 0x50
		return nil
	}
	if len(out) < 16 {
		out[0] = 0x51
		return nil
	}
	if !m.initialized {
		out[0] = 4
		return nil
	}
	if in[8] != 0 || binary.BigEndian.Uint16(in[10:12]) != 0 || (in[16] != 0 && (in[16] != 4 || !m.sfSupported)) {
		out[0] = 3
		return nil
	}
	mod := binary.BigEndian.Uint16(in[6:8])
	if mod != 0 && !(op == 0x936 && mod == 1) && !(op == 0x92f && mod == 1) {
		out[0] = 3
		return nil
	}
	id := binary.BigEndian.Uint32(in[20:24]) & 0xffffff
	ft := m.tables[id]
	if ft != nil && ft.kind != in[16] {
		out[0] = 3
		return nil
	}
	if op != 0x930 && ft == nil && !(op == 0x92f && mod == 1) {
		out[0] = 5
		return nil
	}
	switch op {
	case 0x930:
		ctx := in[24:64]
		maxLevel := uint64(128)
		if in[16] == 4 {
			maxLevel = 255
		}
		if get(ctx, "flow_table_context", "log_size") > 16 || get(ctx, "flow_table_context", "level") >= maxLevel || ctx[0]&0xf0 != 0 {
			out[0] = 3
			return nil
		}
		next := get32(ctx, "flow_table_context", "table_miss_id")
		if get(ctx, "flow_table_context", "table_miss_action") == 1 && (m.tables[next] == nil || m.tables[next].kind != in[16]) {
			out[0] = 5
			return nil
		}
		for id := uint32(1); id <= m.objectLimit(0x930); id++ {
			if m.tables[id] == nil {
				m.tables[id] = &flowTable{kind: in[16], context: bytes.Clone(ctx), groups: make(map[uint32]*flowGroup), entries: make(map[uint32]*flowEntry)}
				binary.BigEndian.PutUint32(out[8:12], id)
				return nil
			}
		}
		out[0] = 0xf
	case 0x92f:
		if mod == 1 {
			if in[16] == 4 {
				m.fdbRoot = 0
			} else {
				m.rootTable = 0
			}
		} else {
			if in[16] == 4 {
				m.fdbRoot = id
			} else {
				m.rootTable = id
			}
		}
	case 0x931:
		if len(ft.groups) != 0 || len(ft.entries) != 0 {
			out[0] = 6
			return nil
		}
		for _, other := range m.tables {
			if get(other.context, "flow_table_context", "table_miss_action") == 1 && get(other.context, "flow_table_context", "table_miss_id") == uint64(id) {
				out[0] = 6
				return nil
			}
			for _, entry := range other.entries {
				if entry.kind == 1 && entry.destination == id {
					out[0] = 6
					return nil
				}
			}
		}
		delete(m.tables, id)
		if m.fdbRoot == id {
			m.fdbRoot = 0
		}
		if m.rootTable == id {
			m.rootTable = 0
		}
	case 0x93c:
		// MODIFY_FLOW_TABLE places its context at byte 24, like CREATE.
		ctx := in[24:64]
		next := get32(ctx, "flow_table_context", "table_miss_id")
		if get(ctx, "flow_table_context", "table_miss_action") == 1 && (m.tables[next] == nil || m.tables[next].kind != ft.kind || get(m.tables[next].context, "flow_table_context", "level") <= get(ft.context, "flow_table_context", "level")) {
			out[0] = 3
			return nil
		}
		set(ft.context, "flow_table_context", "table_miss_action", get(ctx, "flow_table_context", "table_miss_action"))
		set(ft.context, "flow_table_context", "table_miss_id", uint64(next))
	case 0x933:
		start := get32(in, "create_flow_group_in", "start_flow_index")
		end := get32(in, "create_flow_group_in", "end_flow_index")
		mask := section(in, "create_flow_group_in", "match_criteria")
		enabled := get(in, "create_flow_group_in", "match_criteria_enable")
		if start > end || uint64(end) >= uint64(1)<<get(ft.context, "flow_table_context", "log_size") || (enabled > 1 && (!m.sfSupported || enabled&^11 != 0)) || !m.validFlowMask(mask) {
			out[0] = 3
			return nil
		}
		if enabled == 0 {
			mask = make([]byte, 512)
		}
		for _, group := range ft.groups {
			if start <= group.end && end >= group.start {
				out[0] = 3
				return nil
			}
		}
		for group := uint32(1); group <= 64; group++ {
			if ft.groups[group] == nil {
				cloned := bytes.Clone(mask)
				ft.groups[group] = &flowGroup{start, end, cloned, significantWords(cloned)}
				binary.BigEndian.PutUint32(out[8:12], group)
				return nil
			}
		}
		out[0] = 0xf
	case 0x934:
		group := binary.BigEndian.Uint32(in[24:28])
		if ft.groups[group] == nil {
			out[0] = 5
			return nil
		}
		for _, entry := range ft.entries {
			if entry.group == group {
				out[0] = 6
				return nil
			}
		}
		delete(ft.groups, group)
	case 0x938:
		index := binary.BigEndian.Uint32(in[32:36])
		if ft.entries[index] == nil {
			out[0] = 5
			return nil
		}
		delete(ft.entries, index)
		ft.indices = slices.DeleteFunc(ft.indices, func(i uint32) bool { return i == index })
	case 0x936:
		ctx := in[64:]
		index := binary.BigEndian.Uint32(in[32:36])
		groupID := get32(ctx, "flow_context", "group_id")
		group := ft.groups[groupID]
		count := get(ctx, "flow_context", "destination_list_size")
		action := get(ctx, "flow_context", "action")
		counters := get(ctx, "flow_context", "flow_counter_list_size")
		baseAction := action &^ (uint64(8) | 0x4000)
		if group == nil || index < group.start || index > group.end || count > 1 || get(ctx, "flow_context", "extended_destination") != 0 || counters > 1 || baseAction != 2 && baseAction != 4 || uint64(len(in)) != 832+(count+counters)*8 || (action&8 != 0) != (counters == 1) || (baseAction == 2 && count != 0) {
			out[0] = 3
			return nil
		}
		if mod == 0 && ft.entries[index] != nil || mod == 1 && ft.entries[index] == nil {
			out[0] = 4
			return nil
		}
		if ft.entries[index] == nil && len(ft.entries) >= 4096 {
			out[0] = 0xf
			return nil
		}
		entry := &flowEntry{group: groupID, value: bytes.Clone(section(ctx, "flow_context", "match_value")), action: action, flowTag: get32(ctx, "flow_context", "flow_tag")}
		if action&0x4000 != 0 {
			var valid bool
			entry.meter, valid = m.parseMeterAction(ctx)
			if !valid || ft.kind != 4 {
				out[0] = 3
				return nil
			}
		} else if !allZero(ctx[576:608]) {
			out[0] = 3
			return nil
		}
		if counters == 1 {
			if ft.kind != 4 {
				out[0] = 3
				return nil
			}
			position := 768 + int(count)*8
			entry.counter = binary.BigEndian.Uint32(ctx[position : position+4])
			if m.flowCounters[entry.counter] == nil || !allZero(ctx[position+4:position+8]) {
				out[0] = 3
				return nil
			}
		}
		if baseAction == 4 {
			if count != 1 {
				out[0] = 3
				return nil
			}
			dest := ctx[768:776]
			if dest[4]&0x7f != 0 || dest[5] != 0 || dest[4]&0x80 != 0 && get(dest, "dest_format_struct", "destination_eswitch_owner_vhca_id") != get(m.caps[:], "cmd_hca_cap", "vhca_id") {
				out[0] = 3
				return nil
			}
			entry.kind = dest[0]
			entry.destination = binary.BigEndian.Uint32(dest[:4]) & 0xffffff
			switch entry.kind {
			case 0:
				if entry.destination > 65535 {
					out[0] = 3
					return nil
				}
				if ft.kind != 4 || !m.switchVportExists(uint16(entry.destination)) {
					out[0] = 3
					return nil
				}
			case 1:
				next := m.tables[entry.destination]
				if next == nil || next.kind != ft.kind || (get(in, "set_fte_in", "ignore_flow_level") == 0 || ft.kind != 4) && get(next.context, "flow_table_context", "level") <= get(ft.context, "flow_table_context", "level") {
					out[0] = 3
					return nil
				}
			case 2:
				if ft.kind != 0 {
					out[0] = 3
					return nil
				}
				if m.objects[resourceKey{0x900, entry.destination}] == nil {
					out[0] = 5
					return nil
				}
			default:
				out[0] = 3
				return nil
			}
		}
		if ft.entries[index] == nil {
			ft.indices = append(ft.indices, index)
			slices.Sort(ft.indices)
		}
		ft.entries[index] = entry
	}
	return nil
}

var outerMatchFields = []string{"smac_47_16", "smac_15_0", "dmac_47_16", "dmac_15_0", "ethertype", "first_prio", "first_cfi", "first_vid", "ip_protocol", "ip_dscp", "ip_ecn", "cvlan_tag", "svlan_tag", "frag", "ip_version", "tcp_flags", "tcp_sport", "tcp_dport", "udp_sport", "udp_dport"}

func validMatchMask(mask []byte) bool {
	var allowed [512]byte
	for _, name := range outerMatchFields {
		set(allowed[:], "fte_match_set_lyr_2_4", name, ^uint64(0))
	}
	for i := 32; i < 64; i++ {
		allowed[i] = 0xff
	}
	for i, v := range mask {
		if v&^allowed[i] != 0 {
			return false
		}
	}
	return true
}

func packetMatch(frame []byte) [512]byte {
	var match [512]byte
	if len(frame) < 14 {
		return match
	}
	const layout = "fte_match_set_lyr_2_4"
	set(match[:], layout, "dmac_47_16", uint64(binary.BigEndian.Uint32(frame[:4])))
	set(match[:], layout, "dmac_15_0", uint64(binary.BigEndian.Uint16(frame[4:6])))
	set(match[:], layout, "smac_47_16", uint64(binary.BigEndian.Uint32(frame[6:10])))
	set(match[:], layout, "smac_15_0", uint64(binary.BigEndian.Uint16(frame[10:12])))
	ether := binary.BigEndian.Uint16(frame[12:14])
	ip := 14
	if (ether == 0x8100 || ether == 0x88a8) && len(frame) >= 18 {
		name := "cvlan_tag"
		if ether == 0x88a8 {
			name = "svlan_tag"
		}
		set(match[:], layout, name, 1)
		tag := uint64(binary.BigEndian.Uint16(frame[14:16]))
		set(match[:], layout, "first_vid", tag&0xfff)
		set(match[:], layout, "first_cfi", tag>>12&1)
		set(match[:], layout, "first_prio", tag>>13)
		ether = binary.BigEndian.Uint16(frame[16:18])
		ip = 18
	}
	set(match[:], layout, "ethertype", uint64(ether))
	l4 := 0
	var protocol byte
	if ether == 0x800 && len(frame) >= ip+20 && frame[ip]>>4 == 4 {
		set(match[:], layout, "ip_version", 4)
		protocol = frame[ip+9]
		set(match[:], layout, "ip_dscp", uint64(frame[ip+1]>>2))
		set(match[:], layout, "ip_ecn", uint64(frame[ip+1]&3))
		copy(match[44:48], frame[ip+12:ip+16])
		copy(match[60:64], frame[ip+16:ip+20])
		if binary.BigEndian.Uint16(frame[ip+6:ip+8])&0x3fff != 0 {
			set(match[:], layout, "frag", 1)
		} else {
			l4 = ip + int(frame[ip]&15)*4
		}
	} else if ether == 0x86dd && len(frame) >= ip+40 && frame[ip]>>4 == 6 {
		set(match[:], layout, "ip_version", 6)
		protocol = frame[ip+6]
		l4 = ip + 40
		copy(match[32:48], frame[ip+8:ip+24])
		copy(match[48:64], frame[ip+24:ip+40])
		traffic := (frame[ip]&15)<<4 | frame[ip+1]>>4
		set(match[:], layout, "ip_dscp", uint64(traffic>>2))
		set(match[:], layout, "ip_ecn", uint64(traffic&3))
	}
	set(match[:], layout, "ip_protocol", uint64(protocol))
	if l4 > 0 && len(frame) >= l4+4 {
		prefix := ""
		if protocol == 6 {
			prefix = "tcp"
		} else if protocol == 17 {
			prefix = "udp"
		}
		if prefix != "" {
			set(match[:], layout, prefix+"_sport", uint64(binary.BigEndian.Uint16(frame[l4:])))
			set(match[:], layout, prefix+"_dport", uint64(binary.BigEndian.Uint16(frame[l4+2:])))
		}
		if protocol == 6 && len(frame) >= l4+14 {
			set(match[:], layout, "tcp_flags", uint64(binary.BigEndian.Uint16(frame[l4+12:])&0x1ff))
		}
	}
	return match
}

// matchesFlow compares match against a rule's mask and value 8 bytes at a
// time, visiting only the group's precomputed significant words. A
// zero-masked byte can never affect the result, so visiting only spans where
// the mask is nonzero changes no matching semantics; it only avoids work
// across the mostly-unmasked bytes a real rule leaves as "don't care" in the
// 512-byte match_criteria/match_value structs.
func matchesFlow(match *[512]byte, words []int, mask, value []byte) bool {
	for _, i := range words {
		maskWord := binary.BigEndian.Uint64(mask[i : i+8])
		matchWord := binary.BigEndian.Uint64(match[i : i+8])
		valueWord := binary.BigEndian.Uint64(value[i : i+8])
		if matchWord&maskWord != valueWord&maskWord {
			return false
		}
	}
	return true
}

func (m *Model) lookupFlow(table uint32, match [512]byte) *flowEntry {
	hit, _ := m.walkFlow(table, match, nil)
	return hit
}

func (m *Model) walkFlow(table uint32, match [512]byte, visit func(*flowEntry, *[512]byte)) (*flowEntry, [512]byte) {
	for range 64 {
		ft := m.tables[table]
		if ft == nil {
			return nil, match
		}
		var hit *flowEntry
		for _, index := range ft.indices {
			entry := ft.entries[index]
			group := ft.groups[entry.group]
			if matchesFlow(&match, group.words, group.mask, entry.value) {
				hit = entry
				break
			}
		}
		if hit == nil {
			if get(ft.context, "flow_table_context", "table_miss_action") != 1 {
				return nil, match
			}
			table = get32(ft.context, "flow_table_context", "table_miss_id")
			continue
		}
		if visit != nil {
			visit(hit, &match)
		}
		if hit.action&2 != 0 {
			return nil, match
		}
		if hit.kind == 1 {
			table = hit.destination
			continue
		}
		return hit, match
	}
	return nil, match
}

func (m *Model) steerMatch(match [512]byte) (uint32, uint32) {
	hit := m.lookupFlow(m.rootTable, match)
	if hit == nil || hit.kind != 2 {
		return 0, 0
	}
	tir := m.objects[resourceKey{0x900, hit.destination}]
	if tir == nil {
		return 0, 0
	}
	if get(tir.context, "tirc", "disp_type") == 0 {
		return get32(tir.context, "tirc", "inline_rqn"), hit.flowTag
	}
	rqt := m.objects[resourceKey{0x916, get32(tir.context, "tirc", "indirect_table")}]
	if rqt == nil {
		return 0, 0
	}
	count := get(rqt.context, "rqtc", "rqt_actual_size")
	hash := rssHash(tir.context, match)
	return binary.BigEndian.Uint32(rqt.context[240+(uint64(hash)&(count-1))*4:]) & 0xffffff, hit.flowTag
}

func rssHash(tir []byte, match [512]byte) uint32 {
	selector := section(tir, "tirc", "rx_hash_field_selector_outer")
	fields := get(selector, "rx_hash_field_select", "selected_fields")
	tuple := make([]byte, 0, 36)
	ip6 := get(selector, "rx_hash_field_select", "l3_prot_type") != 0
	if fields&1 != 0 {
		if ip6 {
			tuple = append(tuple, match[32:48]...)
		} else {
			tuple = append(tuple, match[44:48]...)
		}
	}
	if fields&2 != 0 {
		if ip6 {
			tuple = append(tuple, match[48:64]...)
		} else {
			tuple = append(tuple, match[60:64]...)
		}
	}
	offset := 20
	if get(selector, "rx_hash_field_select", "l4_prot_type") != 0 {
		offset = 28
	}
	if fields&4 != 0 {
		tuple = append(tuple, match[offset:offset+2]...)
	}
	if fields&8 != 0 {
		tuple = append(tuple, match[offset+2:offset+4]...)
	}
	key := section(tir, "tirc", "rx_hash_toeplitz_key")
	window := binary.BigEndian.Uint32(key[:4])
	var hash uint32
	for bit := 0; bit < len(tuple)*8; bit++ {
		if tuple[bit/8]&(1<<uint(7-bit%8)) != 0 {
			hash ^= window
		}
		next := bit + 32
		window = window<<1 | uint32((key[next/8]>>uint(7-next%8))&1)
	}
	return hash
}
