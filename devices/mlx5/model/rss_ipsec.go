// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import "encoding/binary"

// Primary mlx5 en/rss.c configures direct AH and ESP with SRC|DST|SPI.
// This extracts an identifier only: no authentication, decryption, extension
// traversal or reassembly. An unavailable field remains zero, as with the
// other packetMatch fields. Reject all IPv4 fragments and IPv6 extensions.
func outerIPSecSPI(frame []byte, ip int, ether uint16) (uint32, bool) {
	var start, end int
	var protocol byte
	switch ether {
	case 0x800:
		if len(frame) < ip+20 || frame[ip]>>4 != 4 {
			return 0, false
		}
		header := int(frame[ip]&15) * 4
		length := int(binary.BigEndian.Uint16(frame[ip+2:]))
		if header < 20 || length < header || length > len(frame)-ip || binary.BigEndian.Uint16(frame[ip+6:])&0x3fff != 0 {
			return 0, false
		}
		start, end, protocol = ip+header, ip+length, frame[ip+9]
	case 0x86dd:
		if len(frame) < ip+40 || frame[ip]>>4 != 6 {
			return 0, false
		}
		length := int(binary.BigEndian.Uint16(frame[ip+4:]))
		if length == 0 || length > len(frame)-ip-40 {
			return 0, false
		}
		start, end, protocol = ip+40, ip+40+length, frame[ip+6]
	default:
		return 0, false
	}
	switch protocol {
	case 50: // RFC4303 fixed ESP header: SPI, sequence number.
		if end-start < 8 {
			return 0, false
		}
		return binary.BigEndian.Uint32(frame[start:]), true
	case 51: // RFC4302: next header, payload length, reserved, SPI, sequence.
		if end-start < 12 {
			return 0, false
		}
		length := (int(frame[start+1]) + 2) * 4
		if length < 12 || length > end-start {
			return 0, false
		}
		return binary.BigEndian.Uint32(frame[start+4:]), true
	default:
		return 0, false
	}
}
