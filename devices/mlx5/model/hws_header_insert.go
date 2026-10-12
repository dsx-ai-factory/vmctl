// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

const headerInsertSize = 50

type headerInsertEdit struct {
	argument *hwsLeaf
	offset   uint32
}

func (m *Model) validHeaderInsertBinding(uid uint16, aid, offset uint32, pd *uint32) bool {
	arg := m.hwsLeaves[resourceKey{hwsARG, aid}]
	if arg == nil || arg.owner != uid {
		return false
	}
	start := (uint64(aid%arg.count) + uint64(offset)) * 64
	return start+headerInsertSize <= uint64(len(arg.argData)) && (pd == nil || binary.BigEndian.Uint32(arg.context[16:20]) == *pd)
}

// DOCA's default entropy prediction packs dst16, src16, protocol, dstport,
// srcport; IPv4 addresses occupy the low4 bytes. mlx5dr_crc16_calc uses
// polynomial0x100b, zero seed, MSB-first. Current entropy/RoCE capabilities
// select the whole16-bit result, without an invented ephemeral-port range.
func encapEntropy(frame []byte) (uint16, bool) {
	// The primary flow_hw_calc_encap_hash leaves non-IP tuples zero. Bound
	// this model's non-IP support to complete Ethernet/IPv4 ARP requests/replies.
	if len(frame) >= 14 {
		at, ether := 14, binary.BigEndian.Uint16(frame[12:])
		if (ether == 0x8100 || ether == 0x88a8) && len(frame) >= 18 {
			at, ether = 18, binary.BigEndian.Uint16(frame[16:])
		}
		if ether == 0x806 {
			if len(frame)-at < 28 {
				return 0, false
			}
			arp := frame[at:]
			op := binary.BigEndian.Uint16(arp[6:])
			return 0, binary.BigEndian.Uint16(arp) == 1 && binary.BigEndian.Uint16(arp[2:]) == 0x800 && arp[4] == 6 && arp[5] == 4 && (op == 1 || op == 2)
		}
	}
	ip, end, l4, proto, ok := boundedIP(frame)
	if !ok {
		return 0, false
	}
	switch proto {
	case 6, 17:
		if !validTransportHeader(frame, l4, end, proto) {
			return 0, false
		}
	case 1:
		if frame[ip]>>4 != 4 || end-l4 < 8 {
			return 0, false
		}
	case 58:
		if frame[ip]>>4 != 6 || end-l4 < 8 {
			return 0, false
		}
		// Fixed ND headers must fit inside the declared IPv6 payload. Options
		// stay opaque: this action encapsulates rather than interpreting ND.
		n := 8
		switch frame[l4] {
		case 134:
			n = 16
		case 135, 136:
			n = 24
		case 137:
			n = 40
		}
		if end-l4 < n {
			return 0, false
		}
	default:
		return 0, false
	}
	var tuple [37]byte
	if frame[ip]>>4 == 4 {
		if frame[ip+6]&0x80 != 0 {
			return 0, false
		}
		copy(tuple[12:16], frame[ip+16:ip+20])
		copy(tuple[28:32], frame[ip+12:ip+16])
	} else {
		copy(tuple[:16], frame[ip+24:ip+40])
		copy(tuple[16:32], frame[ip+8:ip+24])
	}
	tuple[32] = proto
	// ICMP identifiers/checksums are not transport ports.
	if proto == 6 || proto == 17 {
		copy(tuple[33:35], frame[l4+2:l4+4])
		copy(tuple[35:37], frame[l4:l4+2])
	}
	var crc uint16
	for _, b := range tuple {
		crc ^= uint16(b) << 8
		for range 8 {
			high := crc & 0x8000
			crc <<= 1
			if high != 0 {
				crc ^= 0x100b
			}
		}
	}
	return crc, true
}
func (p *flowPacket) insertHeader(edit *headerInsertEdit) bool {
	start := uint64(edit.offset)
	if start+headerInsertSize > uint64(len(edit.argument.argData)) || len(p.frame) > limits.MaxFrame-headerInsertSize {
		return false
	}
	entropy, ok := encapEntropy(p.frame)
	if !ok {
		return false
	}
	// The exact observed format is Ethernet/IPv4/UDP/VXLAN, without outer
	// VLAN/options/fragments. These are model bounds, not hardware restrictions.
	var scratch [headerInsertSize]byte
	header := scratch[:]
	copy(header, edit.argument.argData[start:start+headerInsertSize])
	if binary.BigEndian.Uint16(header[12:]) != 0x800 || header[14] != 0x45 || header[23] != 17 || binary.BigEndian.Uint16(header[20:])&0xbfff != 0 || header[42] != 8 || !allZero(header[43:46]) || header[49] != 0 {
		return false
	}
	// DOCA target architecture encapsulation overwrites these fields. UDP
	// checksum is intentionally omitted; the entire inner packet stays exact.
	header[15] &= 0xfc
	clear(header[18:20])
	clear(header[24:26])
	binary.BigEndian.PutUint16(header[16:], uint16(len(p.frame)+headerInsertSize-14)) // #nosec G115 -- frame plus header is bounded by limits.MaxFrame, below 65536.
	binary.BigEndian.PutUint16(header[24:], checksum(header[14:34], 0))
	binary.BigEndian.PutUint16(header[34:], entropy)
	binary.BigEndian.PutUint16(header[38:], uint16(len(p.frame)+headerInsertSize-34)) // #nosec G115 -- frame plus header is bounded by limits.MaxFrame, below 65536.
	clear(header[40:42])
	var result []byte
	if p.owned && cap(p.frame) >= len(p.frame)+headerInsertSize {
		result = p.frame[:len(p.frame)+headerInsertSize]
	} else {
		result = device.AcquirePacket(len(p.frame) + headerInsertSize)
	}
	copy(result[headerInsertSize:], p.frame)
	copy(result, header)
	p.frame, p.owned = result, true
	return true
}
