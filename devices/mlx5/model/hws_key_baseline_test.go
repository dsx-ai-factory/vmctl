// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"fmt"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// Frozen key construction baseline, captured 2026-10-12 before direct extraction.
// Keep this independent of future selector/layout preparation changes. Shared
// field access and sourceGVMI helpers are unchanged by the proposed extraction.
func (m *Model) selectTagFormatBaseline(def *hwsLeaf, match [512]byte, format byte) ([44]byte, error) {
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
		l3, bwc, extended := selectHeaderTypesBaseline(match[pair.matchAt : pair.matchAt+64])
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
		allowed := selectorMaskBaseline(src)
		if mask & ^allowed != 0 {
			return tag, selectorError(def, "parser field or mask is unsupported", diagnostic.Field{Label: "selector tag byte", Value: fmt.Sprint(i)}, diagnostic.Field{Label: "parser byte offset", Value: fmt.Sprint(src)}, diagnostic.Field{Label: "selector mask", Value: fmt.Sprintf("%#02x", mask)}, diagnostic.Field{Label: "supported mask", Value: fmt.Sprintf("%#02x", allowed)})
		}
		tag[i] = hl[src] & mask
	}
	return tag, nil
}

// selectorMask describes implemented parser bits; zero denotes an unsupported
// byte. This is a mapping query, not a fallible validation operation.
func selectorMaskBaseline(src int) byte {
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
func selectHeaderTypesBaseline(header []byte) (l3, bwc, extended byte) {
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
