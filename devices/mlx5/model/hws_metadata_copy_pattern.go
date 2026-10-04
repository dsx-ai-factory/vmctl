// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import "encoding/binary"

// Captured META_COPY_PIPE sequence. Keep this exact list separate from the
// generic pattern register/field set: no arbitrary COPY-to-header support.
var metadataCopyOps = [][8]byte{
	{0x30, 0x54, 24, 8, 0, 4, 8, 0},
	{0x30, 0x53, 0, 0, 0, 0x16, 0, 0},
	{0x30, 0x55, 0, 16, 0, 4, 16, 0},
	{0x30, 0x57, 0, 0, 0, 0x15, 0, 0},
}

func isMetadataCopyOp(a [8]byte) bool {
	for _, op := range metadataCopyOps {
		if a == op {
			return true
		}
	}
	return false
}
func patternHasMetadataCopy(ops [][8]byte) bool {
	for _, a := range ops {
		// C2->IPv4 DIP is also part of the existing reverse NAT64 list.
		// Its old sequence guard rejects a standalone occurrence.
		if a != metadataCopyOps[1] && isMetadataCopyOp(a) {
			return true
		}
	}
	return false
}
func (p *flowPacket) copyMetadataToHeaders(ops [][8]byte, match *[512]byte) bool {
	if !validPatternSequence(ops) {
		return false
	}
	// Lower the two address copies to the existing address-edit executor on a
	// private packet snapshot. This retains its bounded IPv4 TCP/UDP shape and
	// checksum-delta semantics, including UDP omission and checksum-error state.
	// COPY operands come from registers; the externally bound ARG is not data.
	// These private execution views allocate no firmware resource or reference.
	addressOps := [][8]byte{{0x10, 0x16, 0, 0, 0, 0, 0, 0}, {0x10, 0x15, 0, 0, 0, 0, 0, 0}}
	args := make([]byte, 16)
	binary.BigEndian.PutUint32(args[4:], binary.BigEndian.Uint32(match[228:232]))
	binary.BigEndian.PutUint32(args[12:], binary.BigEndian.Uint32(match[212:216]))
	scratch, next := *p, *match
	edit := patternEdit{pattern: &hwsLeaf{pattern: addressOps}, argument: &hwsLeaf{argData: args}}
	if !scratch.applyPattern(&edit, &next) {
		return false
	}
	// DMAC47:16 offsets16/8 select bytes0..2; the lower three MAC bytes survive.
	c3, c4 := binary.BigEndian.Uint32(match[224:228]), binary.BigEndian.Uint32(match[220:224])
	binary.BigEndian.PutUint16(scratch.frame[:2], uint16(c4&0xffff))
	scratch.frame[2] = byte(c3 >> 24)
	set(next[:], "fte_match_set_lyr_2_4", "dmac_47_16", uint64(binary.BigEndian.Uint32(scratch.frame[:4])))
	*p, *match = scratch, next
	return true
}
