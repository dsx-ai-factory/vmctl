// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
)

const hwsPattern = 0x43

// OFED hws/prm.h header_modify_pattern and cmd.c: count at byte32,
// immutable 8-byte operations at byte48. Vendor uses a padded 560-byte input.
// No query layout is documented by these sources; QUERY stays unsupported.
func (m *Model) patternCommand(op, uid uint16, in, out []byte) error {
	id := binary.BigEndian.Uint32(in[8:12])
	if op == 0xa00 {
		if len(in) < 48 || id != 0 || !allZero(in[12:32]) || !allZero(in[33:48]) {
			m.resourceFailure(out, 3)
			return nil
		}
		n := int(in[32])
		end := 48 + n*8
		if n == 0 || n > 64 || (len(in) != end && len(in) != 560) || end > len(in) || !allZero(in[end:]) {
			m.resourceFailure(out, 3)
			return nil
		}
		ops := make([][8]byte, n)
		for i := range ops {
			copy(ops[i][:], in[48+i*8:56+i*8])
			if !validPatternOp(ops[i]) {
				m.resourceFailure(out, 3)
				return nil
			}
		}
		if !validPatternSequence(ops) {
			m.resourceFailure(out, 3)
			return nil
		}
		for id := uint32(1); id <= hwsLeafLimit; id++ {
			key := resourceKey{hwsPattern, id}
			if m.hwsLeaves[key] == nil {
				m.hwsLeaves[key] = &hwsLeaf{owner: uid, count: 1, pattern: ops}
				binary.BigEndian.PutUint32(out[8:], id)
				return nil
			}
		}
		m.resourceFailure(out, 0xf)
		return nil
	}
	leaf := m.hwsLeaves[resourceKey{hwsPattern, id}]
	if leaf == nil {
		m.resourceFailure(out, 5)
		return nil
	}
	if leaf.owner != uid || len(in) != 16 || !allZero(in[12:]) {
		m.resourceFailure(out, 3)
		return nil
	}
	if op != 0xa03 {
		m.resourceFailure(out, 2)
		return nil
	}
	if m.stcReferences(0x0e, id, 1) {
		m.resourceFailure(out, 6)
		return nil
	}
	delete(m.hwsLeaves, resourceKey{hwsPattern, id})
	return nil
}

func patternFieldWidth(f uint16) uint32 {
	switch f {
	case 1, 4, 0x15, 0x16, 0x51, 0x52, 0x53, 0x54, 0x55, 0x56:
		return 32
	case 0x11d, 2, 3, 5:
		return 16
	case 0xa, 0x4a:
		return 8
	case 6:
		return 6
	case 0x73:
		return 2
	}
	return 0
}
func patternRegister(f uint16) int {
	switch f {
	case 0x51:
		return 236
	case 0x52:
		return 232
	case 0x54:
		return 224
	case 0x53:
		return 228
	case 0x55:
		return 220
	case 0x56:
		return 216
	}
	return -1
}
func validPatternOp(a [8]byte) bool {
	if isMetadataCopyOp(a) {
		return true
	}
	if isReverseCopyBackOp(a) {
		return true
	}
	if isReverseSaveOp(a) {
		return true
	}
	if isCopyBackOp(a) {
		return true
	}
	if a == protocolCopyOp {
		return true
	}
	op := a[0] >> 4
	if op == 6 {
		return a[0] == 0x60 && allZero(a[1:])
	}
	if op == 4 {
		return a == [8]byte{0x44, 7, 0, 2}
	}
	if op == 5 {
		return a == [8]byte{0x50, 7, 9, 0}
	}
	field := binary.BigEndian.Uint16(a[:2]) & 0xfff
	width := patternFieldWidth(field)
	length := uint32(a[3])
	if length == 0 {
		length = 32
	}
	if width == 0 || a[2]&0xe0 != 0 || a[3]&0xe0 != 0 || uint32(a[2])+length > width {
		return false
	}
	switch op {
	case 1:
		// SET supports routed Ethernet/IPv4 headers and metadata registers.
		return (field == 1 || field == 2 || field == 4 || field == 5 || field == 0xa || field == 0x15 || field == 0x16 || field == 3 && a[2] == 0 && a[3] == 16 || patternRegister(field) >= 0) && allZero(a[4:])
	case 3:
		dst := binary.BigEndian.Uint16(a[4:6])
		return field != 1 && field != 2 && field != 3 && field != 4 && field != 5 && field != 0xa && a[4]&0xf0 == 0 && a[6]&0xe0 == 0 && a[7] == 0 && patternRegister(dst) >= 0 && uint32(a[6])+length <= 32
	}
	return false
}
func (m *Model) validPatternBinding(uid uint16, pid, aid, offset uint32, pd *uint32) bool {
	pat, arg := m.hwsLeaves[resourceKey{hwsPattern, pid}], m.hwsLeaves[resourceKey{hwsARG, aid}]
	if pat == nil || arg == nil || pat.owner != uid || arg.owner != uid {
		return false
	}
	start := uint64(aid%arg.count) + uint64(offset)
	if start*64+uint64(len(pat.pattern))*8 > uint64(len(arg.argData)) {
		return false
	}
	return pd == nil || binary.BigEndian.Uint32(arg.context[16:20]) == *pd
}
func (m *Model) actionARGReferenced(base, count uint32) bool {
	for key, leaf := range m.hwsLeaves {
		if key.kind != hwsSTC || key.id%leaf.count != 0 {
			continue
		}
		for _, ctx := range leaf.actions {
			id := binary.BigEndian.Uint32(ctx[36:40])
			if (ctx[19] == 0x0e || ctx[19] == 0x0b) && id >= base && id-base < count {
				return true
			}
		}
	}
	return false
}

type patternEdit struct {
	pattern, argument *hwsLeaf
	offset            uint32
}

// RFC1624 equation3: preserve any existing checksum error by applying only
// the changed words, rather than recomputing over arbitrary input bytes.
func checksumDelta(c uint16, old, new uint32) uint16 {
	sum := uint32(^c) + uint32(^uint16(old>>16)) + uint32(uint16(new>>16)) + uint32(^uint16(old&0xffff)) + uint32(uint16(new&0xffff))
	for sum>>16 != 0 {
		sum = (sum & 0xffff) + (sum >> 16)
	}
	return ^uint16(sum)
}

func (p *flowPacket) applyPattern(edit *patternEdit, match *[512]byte) bool {
	// Snapshot operands and packet state: malformed/unsupported packet shapes
	// cannot publish partial bytes or metadata. One model event owns this snapshot.
	ops := edit.pattern.pattern
	start := int(edit.offset)
	end := start + len(ops)*8
	if start < 0 || end > len(edit.argument.argData) {
		return false
	}
	args := append([]byte(nil), edit.argument.argData[start:end]...)
	if patternHasMetadataCopy(ops) {
		return p.copyMetadataToHeaders(ops, match)
	}
	if patternHasReverseCopyBack(ops) {
		return p.restoreIPv4Fields(args, match)
	}
	if patternHasReverseSave(ops) {
		return p.saveIPv6Fields(args, match)
	}
	if patternHasCopyBack(ops) {
		return p.restoreIPv6Fields(args, match)
	}
	if patternHasProtocolCopy(ops) {
		return p.restoreSavedProtocol(match)
	}
	if patternHasStructure(ops) {
		if len(ops) == 7 {
			return p.replaceIPv6Header(args)
		}
		return p.replaceIPv4Header(ops, args)
	}
	frame := append([]byte(nil), p.frame...)
	next := *match
	ip := -1
	needsTransport := false
	for _, a := range ops {
		f := binary.BigEndian.Uint16(a[:2]) & 0xfff
		if a[0]>>4 != 6 && f != 1 && f != 2 && f != 3 && f != 4 && f != 5 && patternRegister(f) < 0 {
			ip = 0
			needsTransport = needsTransport || f != 0xa
		}
	}
	l4, cs := -1, -1
	if ip == 0 {
		// Address edits require bounded IPv4 TCP/UDP packets. TTL-only edits
		// also support ICMP and leave all transport bytes unchanged.
		if len(frame) < 14 {
			return false
		}
		ip = 14
		ether := binary.BigEndian.Uint16(frame[12:14])
		if ether == 0x8100 || ether == 0x88a8 {
			if len(frame) < 18 {
				return false
			}
			ether = binary.BigEndian.Uint16(frame[16:18])
			ip = 18
		}
		if ether != 0x800 || len(frame) < ip+20 || frame[ip] != 0x45 || binary.BigEndian.Uint16(frame[ip+6:ip+8])&0xbfff != 0 {
			return false
		}
		total := int(binary.BigEndian.Uint16(frame[ip+2 : ip+4]))
		if total < 20 || total > len(frame)-ip {
			return false
		}
		l4 = ip + 20
		if needsTransport {
			switch frame[ip+9] {
			case 17:
				if total < 28 || int(binary.BigEndian.Uint16(frame[l4+4:l4+6])) != total-20 {
					return false
				}
				cs = l4 + 6
			case 6:
				if total < 40 || frame[l4+12]>>4 < 5 || int(frame[l4+12]>>4)*4 > total-20 {
					return false
				}
				cs = l4 + 16
			default:
				return false
			}
		}
	}
	for i, a := range ops {
		opcode := a[0] >> 4
		if opcode == 6 {
			continue
		}
		field := binary.BigEndian.Uint16(a[:2]) & 0xfff
		length := uint32(a[3])
		if length == 0 {
			length = 32
		}
		mask := uint32(0xffffffff) >> (32 - length)
		var value uint32
		if opcode == 1 {
			value = binary.BigEndian.Uint32(args[i*8+4:i*8+8]) & mask
		} else {
			if reg := patternRegister(field); reg >= 0 {
				value = binary.BigEndian.Uint32(next[reg : reg+4])
			} else {
				switch field {
				case 0x15:
					value = binary.BigEndian.Uint32(frame[ip+12 : ip+16])
				case 0x16:
					value = binary.BigEndian.Uint32(frame[ip+16 : ip+20])
				case 0x11d:
					value = uint32(binary.BigEndian.Uint16(frame[ip+2 : ip+4]))
				case 0x4a:
					value = uint32(frame[ip+9])
				case 6:
					value = uint32(frame[ip+1] >> 2)
				case 0x73:
					value = uint32(frame[ip+1] & 3)
				}
			}
			value = (value >> a[2]) & mask
			field = binary.BigEndian.Uint16(a[4:6])
		}
		shift := a[2]
		if opcode == 3 {
			shift = a[6]
		}
		if reg := patternRegister(field); reg >= 0 {
			old := binary.BigEndian.Uint32(next[reg : reg+4])
			binary.BigEndian.PutUint32(next[reg:reg+4], old & ^(mask<<shift) | value<<shift)
			continue
		}
		if field == 1 || field == 2 || field == 4 || field == 5 {
			if len(frame) < 14 {
				return false
			}
			at, size, name := 6, 4, "smac_47_16"
			switch field {
			case 2:
				at, size, name = 10, 2, "smac_15_0"
			case 4:
				at, size, name = 0, 4, "dmac_47_16"
			case 5:
				at, size, name = 4, 2, "dmac_15_0"
			}
			var old uint32
			if size == 4 {
				old = binary.BigEndian.Uint32(frame[at:])
			} else {
				old = uint32(binary.BigEndian.Uint16(frame[at:]))
			}
			updated := old & ^(mask<<shift) | value<<shift
			if size == 4 {
				binary.BigEndian.PutUint32(frame[at:], updated)
			} else {
				binary.BigEndian.PutUint16(frame[at:], uint16(updated))
			}
			set(next[:], "fte_match_set_lyr_2_4", name, uint64(updated))
			continue
		}
		if field == 0xa {
			old := uint32(frame[ip+8])
			updated := old & ^(mask<<shift) | value<<shift
			binary.BigEndian.PutUint16(frame[ip+10:], checksumDelta(binary.BigEndian.Uint16(frame[ip+10:]), old<<8, updated<<8))
			frame[ip+8] = byte(updated)
			set(next[:], "fte_match_set_lyr_2_4", "ttl_hoplimit", uint64(updated))
			continue
		}
		at := ip + 12
		if field == 0x16 {
			at = ip + 16
		}
		old := binary.BigEndian.Uint32(frame[at : at+4])
		updated := old & ^(mask<<shift) | value<<shift
		binary.BigEndian.PutUint16(frame[ip+10:ip+12], checksumDelta(binary.BigEndian.Uint16(frame[ip+10:ip+12]), old, updated))
		check := binary.BigEndian.Uint16(frame[cs : cs+2])
		if frame[ip+9] != 17 || check != 0 {
			check = checksumDelta(check, old, updated)
			if frame[ip+9] == 17 && check == 0 {
				check = 0xffff
			}
			binary.BigEndian.PutUint16(frame[cs:cs+2], check)
		}
		binary.BigEndian.PutUint32(frame[at:at+4], updated)
		// Nonstructural address SET updates the addressed parsed field; it
		// does not reparse unrelated structural fields (pat_arg.c).
		parsedAt := 44
		if field == 0x16 {
			parsedAt = 60
		}
		binary.BigEndian.PutUint32(next[parsedAt:parsedAt+4], updated)
	}
	p.frame, p.owned = frame, true
	*match = next
	return true
}

// Inline INSERT uses two-byte words (OFED hws/cmd.c). Only the captured
// forward and binary-derived reverse replacement sequences are supported; other mixes would
// require additional anchor lifetimes not established by this bounded slice.
func patternHasStructure(ops [][8]byte) bool {
	for _, a := range ops {
		if a[0]>>4 == 4 || a[0]>>4 == 5 {
			return true
		}
	}
	return false
}
func validPatternSequence(ops [][8]byte) bool {
	if patternHasMetadataCopy(ops) {
		if len(ops) != len(metadataCopyOps) {
			return false
		}
		for i, a := range ops {
			if a != metadataCopyOps[i] {
				return false
			}
		}
		return true
	}
	if patternHasReverseCopyBack(ops) {
		if len(ops) != len(reverseCopyBackOps) {
			return false
		}
		for i, a := range ops {
			if a != reverseCopyBackOps[i] {
				return false
			}
		}
		return true
	}
	if patternHasReverseSave(ops) {
		if len(ops) != len(reverseSaveOps) {
			return false
		}
		for i, a := range ops {
			if a != reverseSaveOps[i] {
				return false
			}
		}
		return true
	}
	if patternHasCopyBack(ops) {
		if len(ops) != len(copyBackOps) {
			return false
		}
		for i, a := range ops {
			if a != copyBackOps[i] {
				return false
			}
		}
		return true
	}
	if patternHasProtocolCopy(ops) {
		return len(ops) == 2 && ops[0] == protocolCopyOp && ops[1] == [8]byte{0x60}
	}
	if !patternHasStructure(ops) {
		for _, a := range ops {
			if a[0]>>4 != 6 && binary.BigEndian.Uint16(a[:2])&0xfff == 3 {
				return false
			}
		}
		return true
	}
	if (len(ops) != 12 && len(ops) != 7) || ops[0] != [8]byte{0x10, 3, 0, 16} || ops[len(ops)-1] != [8]byte{0x50, 7, 9, 0} {
		return false
	}
	for _, a := range ops[1 : len(ops)-1] {
		if a != [8]byte{0x44, 7, 0, 2} {
			return false
		}
	}
	return true
}

func (p *flowPacket) replaceIPv4Header(ops [][8]byte, args []byte) bool {
	if len(ops) != 12 || !validPatternSequence(ops) || len(p.frame) < 14 || len(p.frame) > limits.MaxFrame-20 {
		return false
	}
	ip, etherAt := 14, 12
	ether := binary.BigEndian.Uint16(p.frame[12:14])
	if ether == 0x8100 || ether == 0x88a8 {
		if len(p.frame) < 18 {
			return false
		}
		ip, etherAt = 18, 16
		ether = binary.BigEndian.Uint16(p.frame[16:18])
	}
	if ether != 0x800 || len(p.frame) < ip+20 || p.frame[ip] != 0x45 || binary.BigEndian.Uint16(p.frame[ip+6:ip+8])&0xbfff != 0 {
		return false
	}
	total := int(binary.BigEndian.Uint16(p.frame[ip+2 : ip+4]))
	if total < 20 || total > len(p.frame)-ip {
		return false
	}
	l4 := ip + 20
	switch p.frame[ip+9] {
	case 17:
		if total < 28 || int(binary.BigEndian.Uint16(p.frame[l4+4:l4+6])) != total-20 {
			return false
		}
	case 6:
		if total < 40 || p.frame[l4+12]>>4 < 5 || int(p.frame[l4+12]>>4)*4 > total-20 {
			return false
		}
	default:
		return false
	}
	// action.c's SET + ten INSERTs + REMOVE requires anchor7 to continue
	// identifying the original IP header. Inserting each word before that
	// moving anchor preserves order; REMOVE then deletes original [IP,L4).
	// This follows the primary construction algorithm, rather than assuming
	// newly inserted temporary headers can be reparsed after every operation.
	frame := make([]byte, 0, len(p.frame)+20)
	frame = append(frame, p.frame[:ip]...)
	binary.BigEndian.PutUint16(frame[etherAt:etherAt+2], uint16(binary.BigEndian.Uint32(args[4:8])&0xffff))
	for i := 1; i <= 10; i++ {
		frame = append(frame, args[i*8+4:i*8+8]...)
	}
	frame = append(frame, p.frame[l4:]...)
	// No checksum repair here: the backup stage intentionally removed the
	// old address contributions, and subsequent stages complete the new header.
	// UDP/TCP, padding, metadata and their checksum bytes remain exact.
	p.frame, p.owned = frame, true
	return true
}

var protocolCopyOp = [8]byte{0x30, 0x55, 0x10, 8, 0, 0x4a, 0, 0}

func patternHasProtocolCopy(ops [][8]byte) bool {
	for _, a := range ops {
		if a == protocolCopyOp {
			return true
		}
	}
	return false
}

// Primary action.c's dedicated NAT64 copy-protocol stage restores the saved
// transport identity after replacement, then requests explicit reparse. This
// is NOT a generic protocol rewrite on an ordinary, complete IP packet.
func (p *flowPacket) restoreSavedProtocol(match *[512]byte) bool {
	frame := p.frame
	if len(frame) < 14 || len(frame) > limits.MaxFrame {
		return false
	}
	ip := 14
	ether := binary.BigEndian.Uint16(frame[12:14])
	if ether == 0x8100 || ether == 0x88a8 {
		if len(frame) < 18 {
			return false
		}
		ether = binary.BigEndian.Uint16(frame[16:18])
		ip = 18
	}
	if ether == 0x800 {
		return p.restoreIPv4Protocol(match, ip)
	}
	if ether != 0x86dd || len(frame) < ip+40 {
		return false
	}
	header := frame[ip : ip+40]
	// Only the observed transitional well-known-prefix skeleton is supported:
	// payload length0,next-header1,hop0, original low32 addresses not restored.
	if binary.BigEndian.Uint64(header[:8]) != 0x6000000000000100 || binary.BigEndian.Uint32(header[8:12]) != 0x0064ff9b || !allZero(header[12:24]) || binary.BigEndian.Uint32(header[24:28]) != 0x0064ff9b || !allZero(header[28:40]) {
		return false
	}
	control := binary.BigEndian.Uint32(match[220:224])
	protocol := byte((control >> 16) & 0xff)
	length := int(control&0xffff) - 20
	if length < 0 || length > len(frame)-(ip+40) {
		return false
	}
	l4 := frame[ip+40 : ip+40+length]
	switch protocol {
	case 17:
		if length < 8 || int(binary.BigEndian.Uint16(l4[4:6])) != length {
			return false
		}
	case 6:
		if length < 20 || l4[12]>>4 < 5 || int(l4[12]>>4)*4 > length {
			return false
		}
	default:
		return false
	}
	frame = append([]byte(nil), frame...)
	frame[ip+6] = protocol
	// The inherited checksum already describes this transport protocol; applying
	// a pseudoheader delta from temporary placeholder1 would corrupt it.
	// Match parser state changes only at the requested action/RTC reparse.
	p.frame, p.owned = frame, true
	return true
}

// Captured vendor stage, independently constructed in primary action.c:
// payload length, hop limit, traffic class, NOP, low address words, length ADD.
var copyBackOps = [7][8]byte{
	{0x30, 0x55, 0, 16, 1, 0x1e, 0, 0},
	{0x10, 0x47, 0, 8, 0, 0, 0, 0},
	{0x30, 0x55, 24, 8, 1, 0x1c, 0, 0},
	{0x60},
	{0x30, 0x56, 0, 0, 0, 0x10, 0, 0},
	{0x30, 0x53, 0, 0, 0, 0x14, 0, 0},
	{0x21, 0x1e, 0, 16, 0, 0, 0, 0},
}

func isCopyBackOp(a [8]byte) bool {
	for i, b := range copyBackOps {
		if i != 3 && a == b {
			return true
		}
	}
	return false
}
func patternHasCopyBack(ops [][8]byte) bool {
	for _, a := range ops {
		if isCopyBackOp(a) {
			return true
		}
	}
	return false
}

func (p *flowPacket) restoreIPv6Fields(args []byte, match *[512]byte) bool {
	frame := p.frame
	if len(frame) < 14 || len(frame) > limits.MaxFrame || len(args) < 56 {
		return false
	}
	ip := 14
	ether := binary.BigEndian.Uint16(frame[12:14])
	if ether == 0x8100 || ether == 0x88a8 {
		if len(frame) < 18 {
			return false
		}
		ether = binary.BigEndian.Uint16(frame[16:18])
		ip = 18
	}
	if ether != 0x86dd || len(frame) < ip+40 {
		return false
	}
	header := frame[ip : ip+40]
	control := binary.BigEndian.Uint32(match[220:224])
	protocol := byte((control >> 16) & 0xff)
	if binary.BigEndian.Uint32(header[:4]) != 0x60000000 || !allZero(header[4:6]) || header[6] != protocol || header[7] != 0 || binary.BigEndian.Uint32(header[8:12]) != 0x0064ff9b || !allZero(header[12:24]) || binary.BigEndian.Uint32(header[24:28]) != 0x0064ff9b || !allZero(header[28:40]) {
		return false
	}
	total := uint16(control & 0xffff)
	// ADD is a 16-bit operation; take its low16 argument, including wrap,
	// then validate the observed translation's supported final packet extent.
	length := uint16((uint32(total) + binary.BigEndian.Uint32(args[52:56])) & 0xffff)
	if total < 20 || int(length) != int(total)-20 || int(length) > len(frame)-ip-40 {
		return false
	}
	l4 := ip + 40
	checkAt := 0
	switch protocol {
	case 17:
		if length < 8 || binary.BigEndian.Uint16(frame[l4+4:l4+6]) != length {
			return false
		}
		checkAt = l4 + 6
	case 6:
		if length < 20 || frame[l4+12]>>4 < 5 || int(frame[l4+12]>>4)*4 > int(length) {
			return false
		}
		checkAt = l4 + 16
	default:
		return false
	}
	check := binary.BigEndian.Uint16(frame[checkAt : checkAt+2])
	// IPv4 zero UDP checksum needs a separate full-checksum translation path;
	// never publish an invalid IPv6 UDP packet through this delta-only stage.
	if protocol == 17 && check == 0 {
		return false
	}
	source, dest := binary.BigEndian.Uint32(match[216:220]), binary.BigEndian.Uint32(match[228:232])
	// The tested 64:ff9b::/96 prefix folds to ffff (one's-complement neutral).
	// Length/protocol already describe the saved transport checksum; only the
	// newly restored address suffixes contribute deltas at this stage.
	check = checksumDelta(check, 0, source)
	check = checksumDelta(check, 0, dest)
	if protocol == 17 && check == 0 {
		check = 0xffff
	}
	frame = append([]byte(nil), frame...)
	header = frame[ip : ip+40]
	binary.BigEndian.PutUint16(header[4:6], length)
	header[7] = byte(binary.BigEndian.Uint32(args[12:16]) & 0xff)
	traffic := byte(control >> 24) // Literal captured COPY; no compensating TOS rotation.
	header[0] = header[0]&0xf0 | traffic>>4
	header[1] = header[1]&0x0f | traffic<<4
	binary.BigEndian.PutUint32(header[20:24], source)
	binary.BigEndian.PutUint32(header[36:40], dest)
	binary.BigEndian.PutUint16(frame[checkAt:checkAt+2], check)
	// These ordinary field edits update their parsed fields directly; they do
	// not require or trigger structural reparse of unrelated packet state.
	next := *match
	copy(next[32:48], header[8:24])
	copy(next[48:64], header[24:40])
	set(next[:], "fte_match_set_lyr_2_4", "ip_dscp", uint64(traffic>>2))
	set(next[:], "fte_match_set_lyr_2_4", "ip_ecn", uint64(traffic&3))
	set(next[:], "fte_match_set_lyr_2_4", "ttl_hoplimit", uint64(header[7]))
	p.frame, p.owned = frame, true
	*match = next
	return true
}

// Predicted from actual nv_hws_action_create_nat64 disassembly 0x986020..b0
// and primary action.c; NOT a captured live command. Scratch-register choice
// matches the attributes observed in the forward commands, not a global ABI.
var reverseSaveOps = [15][8]byte{
	{0x30, 0x10, 0, 0, 0, 0x56, 0, 0},
	{0x30, 0x14, 0, 0, 0, 0x53, 0, 0},
	{0x31, 0x1e, 0, 16, 0, 0x55, 0, 0},
	{0x60},
	{0x30, 0x4a, 0, 8, 0, 0x55, 16, 0},
	{0x60},
	{0x31, 0x1c, 0, 8, 0, 0x55, 24, 0},
	{0x10, 0x0d}, {0x10, 0x0e}, {0x10, 0x0f}, {0x10, 0x10},
	{0x10, 0x11}, {0x10, 0x12}, {0x10, 0x13}, {0x10, 0x14},
}

func isReverseSaveOp(a [8]byte) bool {
	for i, b := range reverseSaveOps {
		if i != 3 && i != 4 && i != 5 && a == b {
			return true
		}
	}
	return false
}
func patternHasReverseSave(ops [][8]byte) bool {
	for _, a := range ops {
		if isReverseSaveOp(a) {
			return true
		}
	}
	return false
}
func (p *flowPacket) saveIPv6Fields(args []byte, match *[512]byte) bool {
	frame := p.frame
	if len(frame) < 14 || len(frame) > limits.MaxFrame || len(args) < 120 {
		return false
	}
	ip := 14
	ether := binary.BigEndian.Uint16(frame[12:14])
	if ether == 0x8100 || ether == 0x88a8 {
		if len(frame) < 18 {
			return false
		}
		ip = 18
		ether = binary.BigEndian.Uint16(frame[16:18])
	}
	if ether != 0x86dd || len(frame) < ip+40 || frame[ip]>>4 != 6 {
		return false
	}
	length := int(binary.BigEndian.Uint16(frame[ip+4 : ip+6]))
	if length == 0 || length > len(frame)-ip-40 {
		return false
	}
	protocol := frame[ip+6]
	l4 := ip + 40
	checkAt := 0
	switch protocol {
	case 17:
		if length < 8 || int(binary.BigEndian.Uint16(frame[l4+4:l4+6])) != length {
			return false
		}
		checkAt = l4 + 6
	case 6:
		if length < 20 || frame[l4+12]>>4 < 5 || int(frame[l4+12]>>4)*4 > length {
			return false
		}
		checkAt = l4 + 16
	default:
		return false // Extension, routing and fragment headers need their own parser.
	}
	check := binary.BigEndian.Uint16(frame[checkAt : checkAt+2])
	if protocol == 17 && check == 0 {
		return false
	}
	next := *match
	binary.BigEndian.PutUint32(next[216:220], binary.BigEndian.Uint32(frame[ip+20:ip+24]))
	binary.BigEndian.PutUint32(next[228:232], binary.BigEndian.Uint32(frame[ip+36:ip+40]))
	traffic := (frame[ip]&15)<<4 | frame[ip+1]>>4
	binary.BigEndian.PutUint32(next[220:224], uint32(traffic)<<24|uint32(protocol)<<16|uint32(binary.BigEndian.Uint16(frame[ip+4:ip+6])))
	frame = append([]byte(nil), frame...)
	for i := 0; i < 8; i++ {
		at := ip + 8 + i*4
		old := binary.BigEndian.Uint32(frame[at : at+4])
		value := binary.BigEndian.Uint32(args[(i+7)*8+4 : (i+7)*8+8])
		check = checksumDelta(check, old, value)
		binary.BigEndian.PutUint32(frame[at:at+4], value)
	}
	if protocol == 17 && check == 0 {
		check = 0xffff
	}
	binary.BigEndian.PutUint16(frame[checkAt:checkAt+2], check)
	copy(next[32:64], frame[ip+8:ip+40])
	p.frame, p.owned = frame, true
	*match = next
	return true
}

// Reverse replacement shape is predicted from vendor disassembly, not live
// captured. The arguments remain real inline words; only the original base
// IPv6 header is removed. Newly inserted temporary headers are not reparsed
// until the caller's explicit action/RTC boundary.
func (p *flowPacket) replaceIPv6Header(args []byte) bool {
	frame := p.frame
	if len(args) < 56 || len(frame) < 14 || len(frame) > limits.MaxFrame {
		return false
	}
	ip := 14
	ether := binary.BigEndian.Uint16(frame[12:14])
	if ether == 0x8100 || ether == 0x88a8 {
		if len(frame) < 18 {
			return false
		}
		ether = binary.BigEndian.Uint16(frame[16:18])
		ip = 18
	}
	if ether != 0x86dd || len(frame) < ip+40 || frame[ip]>>4 != 6 {
		return false
	}
	length := int(binary.BigEndian.Uint16(frame[ip+4 : ip+6]))
	if length == 0 || length > len(frame)-ip-40 {
		return false
	}
	l4 := ip + 40
	switch frame[ip+6] {
	case 17:
		if length < 8 || int(binary.BigEndian.Uint16(frame[l4+4:l4+6])) != length || binary.BigEndian.Uint16(frame[l4+6:l4+8]) == 0 {
			return false
		}
	case 6:
		if length < 20 || frame[l4+12]>>4 < 5 || int(frame[l4+12]>>4)*4 > length {
			return false
		}
	default:
		return false
	}
	result := make([]byte, 0, len(frame)-20)
	result = append(result, frame[:ip]...)
	binary.BigEndian.PutUint16(result[ip-2:ip], uint16(binary.BigEndian.Uint32(args[4:8])&0xffff))
	for i := 1; i <= 5; i++ {
		result = append(result, args[i*8+4:i*8+8]...)
	}
	result = append(result, frame[l4:]...)
	p.frame, p.owned = result, true
	return true
}

// Actual vendor constant-pool seed is DF1/checksum7aff, unlike the older
// public source's DF0/baff. This branch is binary-derived pending capture.
func (p *flowPacket) restoreIPv4Protocol(match *[512]byte, ip int) bool {
	frame := p.frame
	if len(frame) < ip+20 {
		return false
	}
	header := frame[ip : ip+20]
	if binary.BigEndian.Uint32(header[:4]) != 0x45000000 || binary.BigEndian.Uint32(header[4:8]) != 0x00004000 || binary.BigEndian.Uint32(header[8:12]) != 0x00007aff || !allZero(header[12:]) {
		return false
	}
	control := binary.BigEndian.Uint32(match[220:224])
	protocol := byte((control >> 16) & 0xff)
	length := int(control & 0xffff)
	l4 := ip + 20
	if length > len(frame)-l4 {
		return false
	}
	switch protocol {
	case 17:
		if length < 8 || int(binary.BigEndian.Uint16(frame[l4+4:l4+6])) != length || binary.BigEndian.Uint16(frame[l4+6:l4+8]) == 0 {
			return false
		}
	case 6:
		if length < 20 || frame[l4+12]>>4 < 5 || int(frame[l4+12]>>4)*4 > length {
			return false
		}
	default:
		return false
	}
	result := append([]byte(nil), frame...)
	result[ip+9] = protocol
	binary.BigEndian.PutUint16(result[ip+10:ip+12], checksumDelta(0x7aff, 0, uint32(protocol)))
	// Update the IPv4 header checksum only. L4 already carries the saved actual
	// protocol; applying a placeholder0→protocol pseudoheader delta is wrong.
	p.frame, p.owned = result, true
	return true
}

// Actual vendor binary predicts this exact reverse copy-back list. It has not
// been captured live; unlike forward save, reverse save packs the raw TC byte.
var reverseCopyBackOps = [9][8]byte{
	{0x30, 0x55, 0, 16, 1, 0x1d, 0, 0},
	{0x10, 0x0a, 0, 8},
	{0x30, 0x55, 26, 6, 0, 6, 0, 0},
	{0x60},
	{0x30, 0x55, 24, 2, 0, 0x73, 0, 0},
	{0x60},
	{0x30, 0x56, 0, 0, 0, 0x15, 0, 0},
	{0x30, 0x53, 0, 0, 0, 0x16, 0, 0},
	{0x21, 0x1d, 0, 16},
}

func isReverseCopyBackOp(a [8]byte) bool {
	for i, b := range reverseCopyBackOps {
		if i != 3 && i != 5 && a == b {
			return true
		}
	}
	return false
}
func patternHasReverseCopyBack(ops [][8]byte) bool {
	for _, a := range ops {
		// TTL SET is also an ordinary routing action; it alone must not
		// select the specialized NAT64 restore sequence.
		if a != reverseCopyBackOps[1] && isReverseCopyBackOp(a) {
			return true
		}
	}
	return false
}
func (p *flowPacket) restoreIPv4Fields(args []byte, match *[512]byte) bool {
	frame := p.frame
	if len(frame) < 14 || len(frame) > limits.MaxFrame || len(args) < 72 {
		return false
	}
	ip := 14
	ether := binary.BigEndian.Uint16(frame[12:14])
	if ether == 0x8100 || ether == 0x88a8 {
		if len(frame) < 18 {
			return false
		}
		ip = 18
		ether = binary.BigEndian.Uint16(frame[16:18])
	}
	if ether != 0x800 || len(frame) < ip+20 {
		return false
	}
	header := frame[ip : ip+20]
	control := binary.BigEndian.Uint32(match[220:224])
	protocol := byte((control >> 16) & 0xff)
	if binary.BigEndian.Uint32(header[:4]) != 0x45000000 || binary.BigEndian.Uint32(header[4:8]) != 0x00004000 || header[8] != 0 || header[9] != protocol || binary.BigEndian.Uint16(header[10:12]) != checksumDelta(0x7aff, 0, uint32(protocol)) || !allZero(header[12:]) {
		return false
	}
	payload := uint16(control & 0xffff)
	total := uint16((uint32(payload) + binary.BigEndian.Uint32(args[68:72])) & 0xffff)
	if uint32(total) != uint32(payload)+20 || int(total) > len(frame)-ip {
		return false
	}
	l4 := ip + 20
	checkAt := 0
	switch protocol {
	case 17:
		if payload < 8 || binary.BigEndian.Uint16(frame[l4+4:l4+6]) != payload {
			return false
		}
		checkAt = l4 + 6
	case 6:
		if payload < 20 || frame[l4+12]>>4 < 5 || int(frame[l4+12]>>4)*4 > int(payload) {
			return false
		}
		checkAt = l4 + 16
	default:
		return false
	}
	check := binary.BigEndian.Uint16(frame[checkAt : checkAt+2])
	if protocol == 17 && check == 0 {
		return false
	}
	source, dest := binary.BigEndian.Uint32(match[216:220]), binary.BigEndian.Uint32(match[228:232])
	check = checksumDelta(check, 0, source)
	check = checksumDelta(check, 0, dest)
	if protocol == 17 && check == 0 {
		check = 0xffff
	}
	result := append([]byte(nil), frame...)
	updated := result[ip : ip+20]
	// Literal COPY offsets: C4[31:26]→DSCP and C4[25:24]→ECN.
	updated[1] = byte((control>>26)&63)<<2 | byte((control>>24)&3)
	binary.BigEndian.PutUint16(updated[2:4], total)
	updated[8] = byte(binary.BigEndian.Uint32(args[12:16]) & 0xff)
	binary.BigEndian.PutUint32(updated[12:16], source)
	binary.BigEndian.PutUint32(updated[16:20], dest)
	ipCheck := binary.BigEndian.Uint16(header[10:12])
	for at := 0; at < 20; at += 2 {
		if at == 10 {
			continue
		}
		old, new := binary.BigEndian.Uint16(header[at:at+2]), binary.BigEndian.Uint16(updated[at:at+2])
		if old != new {
			ipCheck = checksumDelta(ipCheck, uint32(old), uint32(new))
		}
	}
	binary.BigEndian.PutUint16(updated[10:12], ipCheck)
	binary.BigEndian.PutUint16(result[checkAt:checkAt+2], check)
	// Temporary totalLength0 did not describe the inherited transport checksum;
	// reconstruct length without applying a spurious pseudoheader delta.
	next := *match
	copy(next[44:48], updated[12:16])
	copy(next[60:64], updated[16:20])
	set(next[:], "fte_match_set_lyr_2_4", "ip_dscp", uint64(updated[1]>>2))
	set(next[:], "fte_match_set_lyr_2_4", "ip_ecn", uint64(updated[1]&3))
	set(next[:], "fte_match_set_lyr_2_4", "ttl_hoplimit", uint64(updated[8]))
	p.frame, p.owned = result, true
	*match = next
	return true
}
