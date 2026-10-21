// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"slices"
)

type flowTable struct {
	rtc     bool
	rtcs    [2]uint32
	owner   uint16
	kind    byte
	vport   uint16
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
	actionSTE    *actionSTEJump
	fdbRX        bool     // Explicit STC0x87 transition; never inferred from source metadata.
	branches     []uint32 // Bounded FDB FLOW_TABLE replication destinations.
	tag          *uint32  // HWS TAG action, including an explicit zero.
	etherType    *etherTypeEdit
	metadata     *metadataSet
	pattern      *patternEdit
	headerInsert *headerInsertEdit
	reparse      bool
	modifyHeader uint32
	meter        *meterAction
	counter      uint32
	group        uint32
	value        []byte
	action       uint64
	destination  uint32
	flowTag      uint32
	kind         byte
}

var flowCommands = map[uint16]int{0x92f: 64, 0x930: 64, 0x931: 64, 0x933: 1024, 0x934: 64, 0x936: 832, 0x938: 64, 0x93c: 64}

func (m *Model) flowCommand(op uint16, in, out []byte) error {
	if len(in) < flowCommands[op] {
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
	if m.rtcTableCommand(op, in, out) {
		return nil
	}
	uid, owned := m.steeringOwner(in)
	if m.sharedAnchorOwner(uid) {
		owned = true
	}
	vport, valid := m.flowVport(in)
	if !owned || !valid || uid != 0 && (in[16] == 3 || op == 0x92f || in[16] == 4 && m.switchID == 0) ||
		(in[16] == 3 || uid != 0) && !(validFirmwareFlowCommand(op, in) || m.sharedAnchorOwner(uid) && validSharedFlowCommand(op, in)) {
		m.resourceFailure(out, 3)
		return nil
	}
	mod := binary.BigEndian.Uint16(in[6:8])
	if mod != 0 && !(op == 0x936 && mod == 1) && !(op == 0x92f && mod == 1) {
		m.resourceFailure(out, 3)
		return nil
	}
	id := binary.BigEndian.Uint32(in[20:24]) & 0xffffff
	ft := m.tables[id]
	sharedAdmin := uid == 0 && ft != nil && m.sharedAnchorOwner(ft.owner) && op != 0x92f && op != 0x930
	if sharedAdmin && !validSharedFlowCommand(op, in) {
		m.resourceFailure(out, 3)
		return nil
	}
	if ft != nil && (ft.owner != uid && !sharedAdmin || ft.kind != in[16] || ft.vport != vport) {
		m.resourceFailure(out, 3)
		return nil
	}
	if op != 0x930 && ft == nil && !(op == 0x92f && mod == 1) {
		m.resourceFailure(out, 5)
		return nil
	}
	switch op {
	case 0x930:
		ctx := in[24:64]
		maxLevel := uint64(128)
		if in[16] == 3 {
			maxLevel = 64
		}
		if in[16] == 4 {
			// DPDK HWS mlx5dr_table.c uses the advertised max_ft_level
			// itself for the terminal FDB default-miss table (inclusive).
			maxLevel = 256
		}
		unsupportedFlags := byte(0xf0)
		if in[16] == 4 && m.sfSupported && m.switchID != 0 {
			// Linux bridge enables reformatting on all FDB tables. This is
			// permission for individual rules to request edits, not an edit
			// itself; unsupported reformat actions still fail SET_FTE.
			unsupportedFlags &^= 0x80
		}
		if get(ctx, "flow_table_context", "log_size") > m.flowTableMaxLogSize(in[16]) || get(ctx, "flow_table_context", "level") >= maxLevel || ctx[0]&unsupportedFlags != 0 {
			m.resourceFailure(out, 3)
			return nil
		}
		next := get32(ctx, "flow_table_context", "table_miss_id")
		if get(ctx, "flow_table_context", "table_miss_action") == 1 && (m.tables[next] == nil || m.tables[next].rtc || m.tables[next].owner != uid || m.tables[next].kind != in[16] || m.tables[next].vport != vport || (in[16] == 3 || uid != 0) && get(m.tables[next].context, "flow_table_context", "level") <= get(ctx, "flow_table_context", "level")) {
			m.resourceFailure(out, 5)
			return nil
		}
		if id := m.freeFlowTableID(in[16]); id != 0 {
			candidate := &flowTable{owner: uid, kind: in[16], vport: vport, context: bytes.Clone(ctx), groups: make(map[uint32]*flowGroup), entries: make(map[uint32]*flowEntry)}
			if !m.validRTCMissGraph(id, candidate) {
				m.resourceFailure(out, 3)
				return nil
			}
			m.tables[id] = candidate
			binary.BigEndian.PutUint32(out[8:12], id)
			return nil
		}
		m.resourceFailure(out, 0xf)
	case 0x92f:
		if in[16] == 3 {
			if mod == 1 {
				delete(m.ingressRoots, vport)
			} else {
				m.ingressRoots[vport] = id
			}
			break
		}
		if mod == 1 {
			if in[16] == 1 {
				m.txRoot = 0
			} else if in[16] == 4 {
				m.fdbRoot = 0
			} else {
				m.rootTable = 0
			}
		} else {
			if in[16] == 1 {
				m.txRoot = id
			} else if in[16] == 4 {
				m.fdbRoot = id
			} else {
				m.rootTable = id
			}
		}
	case 0x931:
		if uid != 0 && uid != sharedSteeringUID && ft.rtc {
			m.retireTable(id, ft)
			return nil
		}
		if m.stcReferences(0x82, id, 1) || m.stcReferences(0x87, id, 1) || m.rtcReferences(0x930, id) {
			m.resourceFailure(out, 6)
			return nil
		}
		if len(ft.groups) != 0 || len(ft.entries) != 0 {
			m.resourceFailure(out, 6)
			return nil
		}
		for _, other := range m.tables {
			if get(other.context, "flow_table_context", "table_miss_action") == 1 && get(other.context, "flow_table_context", "table_miss_id") == uint64(id) {
				m.resourceFailure(out, 6)
				return nil
			}
			for _, entry := range other.entries {
				if entry.kind == 1 && entry.destination == id || slices.Contains(entry.branches, id) {
					m.resourceFailure(out, 6)
					return nil
				}
			}
		}
		delete(m.tables, id)
		if ft.kind == 3 && m.ingressRoots[ft.vport] == id {
			delete(m.ingressRoots, ft.vport)
		}
		if m.fdbRoot == id {
			m.fdbRoot = 0
		}
		if m.txRoot == id {
			m.txRoot = 0
		}
		if m.rootTable == id {
			m.rootTable = 0
		}
	case 0x93c:
		// MODIFY_FLOW_TABLE places its context at byte 24, like CREATE.
		ctx := in[24:64]
		next := get32(ctx, "flow_table_context", "table_miss_id")
		if get(ctx, "flow_table_context", "table_miss_action") == 1 && (m.tables[next] == nil || m.tables[next].rtc || m.tables[next].owner != uid || m.tables[next].kind != ft.kind || m.tables[next].vport != ft.vport || get(m.tables[next].context, "flow_table_context", "level") <= get(ft.context, "flow_table_context", "level")) {
			m.resourceFailure(out, 3)
			return nil
		}
		candidate := *ft
		candidate.context = bytes.Clone(ft.context)
		set(candidate.context, "flow_table_context", "table_miss_action", get(ctx, "flow_table_context", "table_miss_action"))
		set(candidate.context, "flow_table_context", "table_miss_id", uint64(next))
		if !m.validRTCMissGraph(id, &candidate) {
			m.resourceFailure(out, 3)
			return nil
		}
		ft.context = candidate.context
	case 0x933:
		start := get32(in, "create_flow_group_in", "start_flow_index")
		end := get32(in, "create_flow_group_in", "end_flow_index")
		mask := section(in, "create_flow_group_in", "match_criteria")
		enabled := get(in, "create_flow_group_in", "match_criteria_enable")
		if start > end || uint64(end) >= uint64(1)<<get(ft.context, "flow_table_context", "log_size") || (enabled > 1 && (!m.sfSupported || enabled&^11 != 0)) || !m.validFlowMask(mask) {
			m.resourceFailure(out, 3)
			return nil
		}
		if enabled == 0 {
			mask = make([]byte, 512)
		}
		for _, group := range ft.groups {
			if start <= group.end && end >= group.start {
				m.resourceFailure(out, 3)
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
		m.resourceFailure(out, 0xf)
	case 0x934:
		group := binary.BigEndian.Uint32(in[24:28])
		if ft.groups[group] == nil {
			m.resourceFailure(out, 5)
			return nil
		}
		for _, entry := range ft.entries {
			if entry.group == group {
				m.resourceFailure(out, 6)
				return nil
			}
		}
		delete(ft.groups, group)
	case 0x938:
		index := binary.BigEndian.Uint32(in[32:36])
		if ft.entries[index] == nil {
			m.resourceFailure(out, 5)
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
		baseAction := action &^ (uint64(8) | 0x4000 | 0x40)
		if group == nil || index < group.start || index > group.end || count > 16 || count > 1 && ft.kind != 4 || get(ctx, "flow_context", "extended_destination") != 0 || counters > 1 || baseAction != 2 && baseAction != 4 && !((ft.kind == 3 || ft.kind == 1) && baseAction == 1) || uint64(len(in)) != 832+(count+counters)*8 || (action&8 != 0) != (counters == 1) || (baseAction != 4 && count != 0) {
			m.resourceFailure(out, 3)
			return nil
		}
		if mod == 0 && ft.entries[index] != nil || mod == 1 && ft.entries[index] == nil {
			m.resourceFailure(out, 4)
			return nil
		}
		if ft.entries[index] == nil && len(ft.entries) >= 4096 {
			m.resourceFailure(out, 0xf)
			return nil
		}
		entry := &flowEntry{group: groupID, value: bytes.Clone(section(ctx, "flow_context", "match_value")), action: action, flowTag: get32(ctx, "flow_context", "flow_tag")}
		modifyID := get32(ctx, "flow_context", "modify_header_id")
		if action&0x40 != 0 {
			if m.modifyHeaders[modifyID] == nil || m.modifyHeaders[modifyID].owner != uid || m.modifyHeaders[modifyID].kind != ft.kind || action&0x4000 != 0 {
				m.resourceFailure(out, 3)
				return nil
			}
			entry.modifyHeader = modifyID
		} else if modifyID != 0 {
			m.resourceFailure(out, 3)
			return nil
		}
		if action&0x4000 != 0 {
			var valid bool
			entry.meter, valid = m.parseMeterAction(ctx)
			if !valid || ft.kind != 4 || uid != 0 {
				m.resourceFailure(out, 3)
				return nil
			}
		} else if !allZero(ctx[576:608]) {
			m.resourceFailure(out, 3)
			return nil
		}
		if counters == 1 {
			if ft.kind != 4 && ft.kind != 1 {
				m.resourceFailure(out, 3)
				return nil
			}
			position := 768 + int(count)*8
			entry.counter = binary.BigEndian.Uint32(ctx[position : position+4])
			if m.flowCounters[entry.counter] == nil || m.flowCounters[entry.counter].owner != uid || !allZero(ctx[position+4:position+8]) {
				m.resourceFailure(out, 3)
				return nil
			}
		}
		if baseAction == 4 {
			if count == 0 {
				m.resourceFailure(out, 3)
				return nil
			}
			if count > 1 {
				// mlx5dr_action.c2534–2675 builds an ordinary FDB firmware
				// island containing same-owner FLOW_TABLE destinations and
				// ignore_flow_level. This does not extend kernel RTC authority.
				// Duplicate destinations remain unsupported in this bounded slice.
				if get(in, "set_fte_in", "ignore_flow_level") != 1 {
					m.resourceFailure(out, 3)
					return nil
				}
				for i := uint64(0); i < count; i++ {
					dest := ctx[768+i*8 : 776+i*8]
					id := binary.BigEndian.Uint32(dest[:4]) & 0xffffff
					next := m.tables[id]
					if dest[0] != 1 || !allZero(dest[4:]) || next == nil || next.owner != uid || next.kind != ft.kind || next.vport != ft.vport || id == binary.BigEndian.Uint32(in[20:24]) || slices.Contains(entry.branches, id) {
						m.resourceFailure(out, 3)
						return nil
					}
					entry.branches = append(entry.branches, id)
				}
			} else {
				dest := ctx[768:776]
				if dest[4]&0x7f != 0 || dest[5] != 0 || dest[4]&0x80 != 0 && get(dest, "dest_format_struct", "destination_eswitch_owner_vhca_id") != get(m.caps[:], "cmd_hca_cap", "vhca_id") {
					m.resourceFailure(out, 3)
					return nil
				}
				entry.kind = dest[0]
				entry.destination = binary.BigEndian.Uint32(dest[:4]) & 0xffffff
				switch entry.kind {
				case 0:
					if entry.destination > 65535 {
						m.resourceFailure(out, 3)
						return nil
					}
					if ft.kind != 4 || !m.switchVportExists(uint16(entry.destination)) {
						m.resourceFailure(out, 3)
						return nil
					}
				case 1:
					next := m.tables[entry.destination]
					if next == nil || (next.rtc || next.owner != uid) && !m.kernelRTCEntry(ft, next, in, dest) && !m.sharedAnchorContinuation(ft, next, in, dest) || next.kind != ft.kind || next.vport != ft.vport || (get(in, "set_fte_in", "ignore_flow_level") == 0 || ft.kind != 4 && !m.sharedAnchorOwner(ft.owner)) && get(next.context, "flow_table_context", "level") <= get(ft.context, "flow_table_context", "level") {
						m.resourceFailure(out, 3)
						return nil
					}
				case 2:
					if ft.kind != 0 {
						m.resourceFailure(out, 3)
						return nil
					}
					if m.objects[resourceKey{0x900, entry.destination}] == nil {
						m.resourceFailure(out, 5)
						return nil
					}
					if m.objects[resourceKey{0x900, entry.destination}].owner != uid && !m.kernelTIREntry(ft, entry, in, dest) {
						m.resourceFailure(out, 3)
						return nil
					}
				default:
					m.resourceFailure(out, 3)
					return nil
				}
			}
		}
		if (ft.kind == 3 || uid != 0 || sharedAdmin || m.rtcEntry(entry) || m.rtcEntry(ft.entries[index]) || m.ownedTIREntry(entry) || m.ownedTIREntry(ft.entries[index])) && mod == 1 {
			old := ft.entries[index]
			mask := in[27]
			if entry.group != old.group || !bytes.Equal(entry.value, old.value) ||
				mask&1 == 0 && (entry.action != old.action || entry.modifyHeader != old.modifyHeader) ||
				mask&2 == 0 && entry.flowTag != old.flowTag ||
				mask&4 == 0 && (entry.kind != old.kind || entry.destination != old.destination || !slices.Equal(entry.branches, old.branches)) {
				m.resourceFailure(out, 3)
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

func packetMatchOuter(frame []byte) [512]byte {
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
	var protocol byte
	if ether == 0x800 && len(frame) >= ip+20 && frame[ip]>>4 == 4 {
		set(match[:], layout, "ip_version", 4)
		set(match[:], layout, "ttl_hoplimit", uint64(frame[ip+8]))
		protocol = frame[ip+9]
		set(match[:], layout, "ip_dscp", uint64(frame[ip+1]>>2))
		set(match[:], layout, "ip_ecn", uint64(frame[ip+1]&3))
		header := int(frame[ip]&15) * 4
		total := int(binary.BigEndian.Uint16(frame[ip+2:]))
		if header >= 20 && total >= header && total <= len(frame)-ip {
			copy(match[44:48], frame[ip+12:ip+16])
			copy(match[60:64], frame[ip+16:ip+20])
		}
		if binary.BigEndian.Uint16(frame[ip+6:ip+8])&0x3fff != 0 {
			set(match[:], layout, "frag", 1)
		}
	} else if ether == 0x86dd && len(frame) >= ip+40 && frame[ip]>>4 == 6 {
		set(match[:], layout, "ip_version", 6)
		set(match[:], layout, "ttl_hoplimit", uint64(frame[ip+7]))
		protocol = frame[ip+6]
		// Empty IPv6 payloads still have valid base addresses, including
		// the temporary NAT64 header before later actions restore its length.
		if int(binary.BigEndian.Uint16(frame[ip+4:])) <= len(frame)-ip-40 {
			copy(match[32:48], frame[ip+8:ip+24])
			copy(match[48:64], frame[ip+24:ip+40])
		}
		traffic := (frame[ip]&15)<<4 | frame[ip+1]>>4
		set(match[:], layout, "ip_dscp", uint64(traffic>>2))
		set(match[:], layout, "ip_ecn", uint64(traffic&3))
	}
	set(match[:], layout, "ip_protocol", uint64(protocol))
	// Transport fields require a complete, unfragmented IP datagram and a
	// valid direct TCP/UDP header. Ethernet padding is never a port source.
	_, end, l4, transport, valid := boundedIP(frame)
	if valid && validTransportHeader(frame, l4, end, transport) {
		prefix := "tcp"
		if transport == 17 {
			prefix = "udp"
		}
		set(match[:], layout, prefix+"_sport", uint64(binary.BigEndian.Uint16(frame[l4:])))
		set(match[:], layout, prefix+"_dport", uint64(binary.BigEndian.Uint16(frame[l4+2:])))
		if transport == 6 {
			set(match[:], layout, "tcp_flags", uint64(binary.BigEndian.Uint16(frame[l4+12:])&0x1ff))
			set(match[256:], "fte_match_set_misc3", "outer_tcp_seq_num", uint64(binary.BigEndian.Uint32(frame[l4+4:l4+8])))
		}
	}
	// The shared TCP/ICMP selector starts with ICMP type and code. Require
	// the complete base ICMP header within IP bounds, never Ethernet padding.
	if valid && end-l4 >= 8 {
		prefix := ""
		if ether == 0x800 && transport == 1 {
			prefix = "icmp"
		} else if ether == 0x86dd && transport == 58 {
			prefix = "icmpv6"
		}
		if prefix != "" {
			set(match[256:], "fte_match_set_misc3", prefix+"_type", uint64(frame[l4]))
			set(match[256:], "fte_match_set_misc3", prefix+"_code", uint64(frame[l4+1]))
		}
	}
	// AH/ESP SPI is parser-owned misc state. Honor IP and security-header
	// bounds independently of the legacy transport parser; padding is not IP.
	if spi, ok := outerIPSecSPI(frame, ip, ether); ok {
		set(match[64:], "fte_match_set_misc", "outer_esp_spi", uint64(spi))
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

func (m *Model) lookupFlow(table uint32, match [512]byte) (*flowEntry, error) {
	hit, _, err := m.walkFlow(table, match, nil)
	if err != nil {
		return nil, err
	}
	if hit != nil && len(hit.branches) != 0 {
		return nil, nil
	}
	return hit, nil
}

type flowEnd byte

const (
	flowMiss flowEnd = iota
	flowHit
	flowDrop
	flowInvalid
)

func (m *Model) walkFlow(table uint32, match [512]byte, effects *flowWalkEffects) (*flowEntry, [512]byte, error) {
	hit, result, _, err := m.walkFlowResult(table, match, effects)
	return hit, result, err
}

func (m *Model) walkFlowResult(table uint32, match [512]byte, effects *flowWalkEffects) (*flowEntry, [512]byte, flowEnd, error) {
	return m.walkPacketFlowResult(table, match, effects, nil)
}

func (m *Model) walkPacketFlowResult(table uint32, match [512]byte, effects *flowWalkEffects, packet *flowPacket) (*flowEntry, [512]byte, flowEnd, error) {
	invalid := func(condition string) error {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "mlx5 packet steering failed", Fields: []diagnostic.Field{{Label: "flow table ID", Value: fmt.Sprint(table)}, {Label: "rejected condition", Value: condition}}}
	}
	var nextAction *actionSTEJump
	for range 64 {
		if packet != nil && packet.budget != nil {
			if *packet.budget == 0 {
				return nil, match, flowInvalid, invalid("packet traversal budget exhausted")
			}
			*packet.budget--
		}
		var hit *flowEntry
		var hashValid bool
		var hash uint32 // Local to this RTC lookup; never inherited across tables.
		if nextAction != nil {
			var err error
			hit, err = m.lookupActionSTE(nextAction)
			if err != nil {
				return nil, match, flowInvalid, fmt.Errorf("action STE lookup: %w", err)
			}
			nextAction = nil
		} else {
			ft := m.tables[table]
			if ft == nil {
				if table == 0 {
					return nil, match, flowMiss, nil
				}
				return nil, match, flowInvalid, invalid("flow table missing or retired")
			}
			if ft.rtc {
				var next uint32
				var err error
				hit, next, hash, err = m.rtcMatchHashDirection(ft, match, packet != nil && packet.fdbRX)
				if err != nil {
					return nil, match, flowInvalid, fmt.Errorf("flow table=%d: %w", table, err)
				}
				hashValid = hit != nil
				if hit == nil && next != 0 {
					table = next
					continue
				}
			}
			for _, index := range ft.indices {
				entry := ft.entries[index]
				group := ft.groups[entry.group]
				if matchesFlow(&match, group.words, group.mask, entry.value) {
					hit = entry
					hashValid = false
					break
				}
			}
			if hit == nil {
				if get(ft.context, "flow_table_context", "table_miss_action") != 1 {
					return nil, match, flowMiss, nil
				}
				table = get32(ft.context, "flow_table_context", "table_miss_id")
				continue
			}

		}
		if hit.etherType != nil {
			if packet == nil {
				return nil, match, flowInvalid, invalid("EtherType action requires packet context")
			}
			if !packet.setEtherType(*hit.etherType, &match) {
				return nil, match, flowDrop, nil
			}
		}
		if hit.pattern != nil {
			if packet == nil {
				return nil, match, flowInvalid, invalid("modify-header pattern requires packet context")
			}
			if !packet.applyPattern(hit.pattern, &match) {
				return nil, match, flowDrop, nil
			}
		}
		if hit.headerInsert != nil {
			if packet == nil {
				return nil, match, flowInvalid, invalid("header insertion requires packet context")
			}
			if !packet.insertHeader(hit.headerInsert) {
				return nil, match, flowDrop, nil
			}
		}
		if hit.metadata != nil {
			if hit.metadata.fromHashResult {
				if packet == nil || !hashValid {
					return nil, match, flowInvalid, invalid("hash-result action requires packet context and a hash match")
				}
				action := *hit.metadata
				action.value = (hash << action.dstShift) & action.mask
				action.apply(&match)
			} else if hit.metadata.toRegisterB {
				if packet == nil {
					return nil, match, flowInvalid, invalid("register B action requires packet context")
				}
				packet.registerB = binary.BigEndian.Uint32(match[hit.metadata.src : hit.metadata.src+4])
			} else {
				hit.metadata.apply(&match)
			}
		}
		if header := m.modifyHeaders[hit.modifyHeader]; header != nil {
			for _, action := range header.actions {
				if action.fromRegisterA {
					if packet == nil {
						return nil, match, flowInvalid, invalid("register A action requires packet context")
					}
					binary.BigEndian.PutUint32(match[action.dst:action.dst+4], packet.registerA)
				} else {
					action.apply(&match)
				}
			}
		}
		if effects != nil {
			effects.apply(m, hit, &match)
		}
		// RTC ALWAYS applies after this STE's actions and before the next
		// lookup. STC IGNORE inherits it; explicit STC reparse remains valid.
		if hit.tag != nil {
			if packet == nil {
				return nil, match, flowInvalid, invalid("flow-tag action requires packet context")
			}
			packet.flowTag = *hit.tag
		} else if packet != nil && hit.kind == 2 && hit.flowTag != 0 {
			// Preserve legacy TIR-terminal nonzero FTE tags; other legacy
			// destinations never supplied CQE tags. A default-zero terminal FTE does
			// not erase an explicit HWS mark carried through another table.
			packet.flowTag = hit.flowTag
		}
		if hit.reparse {
			if packet == nil {
				return nil, match, flowInvalid, invalid("reparse action requires packet context")
			}
			if !packet.refresh(&match) {
				return nil, match, flowDrop, nil
			}
		}
		if hit.fdbRX {
			if packet == nil {
				return nil, match, flowInvalid, invalid("FDB RX action requires packet context")
			}
			packet.fdbRX = true
		}
		if hit.action&2 != 0 {
			return nil, match, flowDrop, nil
		}
		if len(hit.branches) != 0 {
			return hit, match, flowHit, nil
		}
		if hit.actionSTE != nil {
			nextAction = hit.actionSTE
			continue
		}
		if hit.kind == 1 {
			table = hit.destination
			continue
		}
		return hit, match, flowHit, nil
	}
	return nil, match, flowInvalid, invalid("flow traversal hop limit exceeded")
}

// NIC packet steering shares the same edit/reparse walker as the FDB.
// Read-only match queries remain separate and cannot silently execute edits.
func (m *Model) steerPacket(match [512]byte, frame []byte, registerB uint32) (uint32, uint32, uint32, []byte, [512]byte, error) {
	return m.steerPacketTagged(match, frame, registerB, 0)
}
func (m *Model) steerPacketTagged(match [512]byte, frame []byte, registerB, flowTag uint32) (uint32, uint32, uint32, []byte, [512]byte, error) {
	packet := &flowPacket{frame: frame, registerB: registerB, flowTag: flowTag}
	hit, match, _, err := m.walkPacketFlowResult(m.rootTable, match, nil, packet)
	if err != nil {
		return 0, 0, 0, nil, match, err
	}
	rqn, _ := m.resolveTIR(hit, match)
	return rqn, packet.flowTag, packet.registerB, packet.frame, match, nil
}

func (m *Model) resolveTIR(hit *flowEntry, match [512]byte) (uint32, uint32) {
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
	inner := section(tir, "tirc", "rx_hash_field_selector_inner")
	if get(inner, "rx_hash_field_select", "selected_fields") != 0 {
		selector = inner
		copy(match[:64], match[128:192])
		set(match[64:], "fte_match_set_misc", "outer_esp_spi", get(match[64:], "fte_match_set_misc", "inner_esp_spi"))
	}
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
	if fields&16 != 0 {
		var spi [4]byte
		binary.BigEndian.PutUint32(spi[:], get32(match[64:], "fte_match_set_misc", "outer_esp_spi"))
		tuple = append(tuple, spi[:]...)
	}
	key := section(tir, "tirc", "rx_hash_toeplitz_key")
	if len(tuple)*8+32 > len(key)*8 {
		return 0 // Unsupported overlong tuple; owned TIR validation rejects it.
	}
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
