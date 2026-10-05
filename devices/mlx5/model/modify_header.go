// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "encoding/binary"

// metadataSet represents bounded SET/COPY operations on supported C registers. These actions
// operate on packet metadata, never on guest Ethernet bytes.
const modifyHeaderLimit = 128 // One context per host/SF/uplink, plus replacement headroom.

type metadataSet struct {
	mask, value        uint32
	dst, src           int
	srcShift, dstShift uint32
	copy               bool
	toRegisterB        bool
	fromRegisterA      bool
	fromHashResult     bool
}

type modifyHeader struct {
	owner   uint16
	kind    byte
	actions []metadataSet
}

func (a metadataSet) apply(match *[512]byte) {
	value := a.value
	if a.copy {
		value = (binary.BigEndian.Uint32(match[a.src:a.src+4]) >> a.srcShift) << a.dstShift & a.mask
	}
	old := binary.BigEndian.Uint32(match[a.dst : a.dst+4])
	binary.BigEndian.PutUint32(match[a.dst:a.dst+4], old&^a.mask|value)
}

// Owned NIC_RX/FDB and kernel-only ingress ACL contexts share register edits.
// Other fields/actions remain unsupported.
func (m *Model) modifyHeaderCommand(op uint16, in, out []byte) error {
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
	if !owned || !m.sfSupported || m.switchID == 0 || !allZero(in[4:8]) {
		m.resourceFailure(out, 3)
		return nil
	}
	if op == 0x941 {
		if len(in) != 16 || !allZero(in[12:]) {
			m.resourceFailure(out, 3)
			return nil
		}
		id := binary.BigEndian.Uint32(in[8:12])
		if m.modifyHeaders[id] == nil {
			m.resourceFailure(out, 5)
			return nil
		}
		if m.modifyHeaders[id].owner != uid {
			m.resourceFailure(out, 3)
			return nil
		}
		for _, table := range m.tables {
			for _, entry := range table.entries {
				if entry.modifyHeader == id {
					m.resourceFailure(out, 6)
					return nil
				}
			}
		}
		delete(m.modifyHeaders, id)
		return nil
	}
	count := int(in[15])
	if !allZero(in[8:12]) || (in[12] != 4 && in[12] != 3 && in[12] != 0 && in[12] != 1) || uid != 0 && in[12] == 3 || !allZero(in[13:15]) || count == 0 || count > 8 || len(in) != 16+8*count {
		m.resourceFailure(out, 3)
		return nil
	}
	actions := make([]metadataSet, 0, count)
	for i := 0; i < count; i++ {
		a := in[16+8*i : 24+8*i]
		action, valid := parseMetadataAction(a)
		// NIC_TX COPY A->C1 (captured in a root action). A comes from SEND/TSO
		// Ethernet-segment metadata, or B at the hairpin RX->TX boundary.
		if in[12] == 1 && binary.BigEndian.Uint64(a) == 0x3049000000520000 {
			action, valid = metadataSet{fromRegisterA: true, dst: 232}, true
		}
		if !valid {
			m.resourceFailure(out, 3)
			return nil
		}
		actions = append(actions, action)
	}
	for id := uint32(1); id <= modifyHeaderLimit; id++ {
		if m.modifyHeaders[id] == nil {
			m.modifyHeaders[id] = &modifyHeader{owner: uid, kind: in[12], actions: actions}
			binary.BigEndian.PutUint32(out[8:12], id)
			return nil
		}
	}
	m.resourceFailure(out, 0xf)
	return nil
}

// PRM modification field IDs; match misc2 stores C7..C0 in reverse order.
func metadataRegister(field uint16) (int, bool) {
	switch field {
	case 0x51:
		return 236, true
	case 0x52:
		return 232, true
	case 0x53:
		return 228, true
	case 0x54:
		return 224, true
	case 0x55:
		return 220, true
	case 0x56:
		return 216, true
	case 0x57:
		return 212, true
	case 0x58:
		return 208, true
	}
	return 0, false
}
func parseMetadataAction(a []byte) (metadataSet, bool) {
	var result metadataSet
	if len(a) != 8 || a[2]&0xe0 != 0 || a[3]&0xe0 != 0 {
		return result, false
	}
	n := uint32(a[3])
	if n == 0 {
		n = 32
	}
	offset := uint32(a[2])
	if offset+n > 32 {
		return result, false
	}
	field := binary.BigEndian.Uint16(a[:2]) & 0xfff
	at, ok := metadataRegister(field)
	if !ok {
		return result, false
	}
	mask := ^uint32(0) >> (32 - n)
	switch a[0] >> 4 {
	case 1:
		result = metadataSet{mask: mask << offset, value: (binary.BigEndian.Uint32(a[4:]) & mask) << offset, dst: at}
	case 3:
		dst, valid := metadataRegister(binary.BigEndian.Uint16(a[4:6]))
		dstoff := uint32(a[6])
		if !valid || a[6]&0xe0 != 0 || a[7] != 0 || dstoff+n > 32 {
			return result, false
		}
		result = metadataSet{mask: mask << dstoff, dst: dst, src: at, srcShift: offset, dstShift: dstoff, copy: true}
	default:
		return result, false
	}
	return result, true
}

// The observed HWS COPY C1->B restores full-width software RX metadata.
// B is distinct from both matching fields and the24-bit flow-tag mark.
// Other B operations are unsupported until their contracts are implemented.
func parseHWSMetadataAction(a []byte) (metadataSet, bool) {
	// Captured COPY HASH_RESULT forms copy all32 bits to C5 or the low8
	// bits to C1 bits4..11. This is the current matcher's hash calculation,
	// not RSS or its bucket index.
	if len(a) == 8 && binary.BigEndian.Uint64(a) == 0x3081000000560000 {
		return metadataSet{dst: 216, mask: 0xffffffff, fromHashResult: true}, true
	}
	if len(a) == 8 && binary.BigEndian.Uint64(a) == 0x3081000800520400 {
		return metadataSet{dst: 232, mask: 0xff0, dstShift: 4, fromHashResult: true}, true
	}
	if len(a) == 8 && binary.BigEndian.Uint64(a) == 0x3052000000500000 {
		return metadataSet{src: 232, toRegisterB: true}, true
	}
	return parseMetadataAction(a)
}
