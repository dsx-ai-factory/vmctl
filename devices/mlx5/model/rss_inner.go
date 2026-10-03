// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import "encoding/binary"

// en/rss.c builds both outer and inner TIRs with tunneled_offload_en. A
// single active selector is unambiguous; mixed-selector fallback is not yet
// implemented. SPI replaces ports, keeping the Toeplitz tuple at most 36B.
func validRSSSelectors(ctx []byte) bool {
	outer := section(ctx, "tirc", "rx_hash_field_selector_outer")
	inner := section(ctx, "tirc", "rx_hash_field_selector_inner")
	for _, s := range [][]byte{outer, inner} {
		f := get(s, "rx_hash_field_select", "selected_fields")
		if f & ^uint64(31) != 0 || f&16 != 0 && (f&12 != 0 || get(s, "rx_hash_field_select", "l4_prot_type") != 0) {
			return false
		}
	}
	if get(inner, "rx_hash_field_select", "selected_fields") != 0 {
		return get(ctx, "tirc", "tunneled_offload_en") == 1 && get(outer, "rx_hash_field_select", "selected_fields") == 0
	}
	return true
}

func packetMatch(frame []byte) [512]byte {
	match := packetMatchOuter(frame)
	if inner := vxlanInner(frame); inner != nil {
		parsed := packetMatchOuter(inner) // Exactly one tunnel layer; no recursion.
		copy(match[128:192], parsed[:64])
		set(match[64:], "fte_match_set_misc", "inner_esp_spi", get(parsed[64:], "fte_match_set_misc", "outer_esp_spi"))
	}
	return match
}

// boundedIP supplies one Ethernet/VLAN IP datagram, excluding padding and
// fragments/extensions. Transport parsers separately validate the L4 header.
func boundedIP(frame []byte) (ip, end, l4 int, proto byte, ok bool) {
	if len(frame) < 14 {
		return
	}
	ip = 14
	ether := binary.BigEndian.Uint16(frame[12:])
	if ether == 0x8100 || ether == 0x88a8 {
		if len(frame) < 18 {
			return
		}
		ip = 18
		ether = binary.BigEndian.Uint16(frame[16:])
	}
	switch ether {
	case 0x800:
		if len(frame) < ip+20 || frame[ip]>>4 != 4 {
			return
		}
		h := int(frame[ip]&15) * 4
		n := int(binary.BigEndian.Uint16(frame[ip+2:]))
		if h < 20 || n < h || n > len(frame)-ip || binary.BigEndian.Uint16(frame[ip+6:])&0x3fff != 0 {
			return
		}
		end, l4, proto = ip+n, ip+h, frame[ip+9]
	case 0x86dd:
		if len(frame) < ip+40 || frame[ip]>>4 != 6 {
			return
		}
		n := int(binary.BigEndian.Uint16(frame[ip+4:]))
		if n == 0 || n > len(frame)-ip-40 {
			return
		}
		end, l4, proto = ip+40+n, ip+40, frame[ip+6]
	default:
		return
	}
	ok = true
	return
}

// lib/vxlan.c documents the hardware default UDP port 4789. Custom ports,
// Geneve/GRE/IPIP and VXLAN extensions are outside this bounded parser.
func vxlanInner(frame []byte) []byte {
	_, end, udp, proto, ok := boundedIP(frame)
	if !ok || proto != 17 || end-udp < 16 || binary.BigEndian.Uint16(frame[udp+2:]) != 4789 {
		return nil
	}
	n := int(binary.BigEndian.Uint16(frame[udp+4:]))
	if n < 16 || n > end-udp {
		return nil
	}
	vx := frame[udp+8 : udp+16]
	if vx[0] != 8 || !allZero(vx[1:4]) || vx[7] != 0 {
		return nil
	}
	inner := frame[udp+16 : udp+n]
	innerIP, innerEnd, l4, p, valid := boundedIP(inner)
	if !valid {
		return nil
	}
	switch p {
	case 6:
		if innerEnd-l4 < 20 {
			return nil
		}
		h := int(inner[l4+12]>>4) * 4
		if h < 20 || h > innerEnd-l4 {
			return nil
		}
	case 17:
		if innerEnd-l4 < 8 {
			return nil
		}
		n := int(binary.BigEndian.Uint16(inner[l4+4:]))
		if n < 8 || n > innerEnd-l4 {
			return nil
		}
	case 1, 58:
		if innerEnd-l4 < 8 || p == 1 && inner[innerIP]>>4 != 4 || p == 58 && inner[innerIP]>>4 != 6 {
			return nil
		}
	case 50, 51:
		// The shared SPI parser validates the security header; malformed
		// headers have no inner tuple, rather than reading Ethernet padding.
		ip := 14
		ether := binary.BigEndian.Uint16(inner[12:])
		if ether == 0x8100 || ether == 0x88a8 {
			ip = 18
			ether = binary.BigEndian.Uint16(inner[16:])
		}
		if _, valid := outerIPSecSPI(inner[:innerEnd], ip, ether); !valid {
			return nil
		}
	default:
		return nil
	}
	return inner[:innerEnd]
}

// validTransportHeader validates only direct TCP and UDP; other protocols and
// extension chains do not publish transport ports.
func validTransportHeader(frame []byte, l4, end int, protocol byte) bool {
	switch protocol {
	case 6:
		if end-l4 < 20 {
			return false
		}
		n := int(frame[l4+12]>>4) * 4
		return n >= 20 && n <= end-l4
	case 17:
		if end-l4 < 8 {
			return false
		}
		n := int(binary.BigEndian.Uint16(frame[l4+4:]))
		return n >= 8 && n <= end-l4
	}
	return false
}
