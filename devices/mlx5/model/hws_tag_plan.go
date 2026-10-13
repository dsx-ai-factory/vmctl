// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

// Plans are owned by the model event thread, like the definer itself. The
// context snapshot also handles synthetic/test definers edited in place.
type hwsTagPlan struct {
	context [128]byte
	ops     []tagExtract
}
type tagExtract struct {
	src, dst, size int
	kind           byte
	mask           byte
}

const (
	tagCopy byte = iota
	tagIPv4
	tagIPv6
	tagPorts
	tagDerived
	tagLegacy
)

// Translate the definer's virtual header offsets into match-buffer offsets.
// Unsupported selections retain the legacy diagnostic path; creation does not
// reject opaque selectors any earlier than it did before.
func compileTagPlan(ctx [128]byte, format byte) *hwsTagPlan {
	p := &hwsTagPlan{context: ctx}
	var selectors [44]int
	for i, at := range []int{35, 34, 33, 32, 39, 38} {
		for j := 0; j < 4; j++ {
			selectors[(5-i)*4+j] = int(ctx[at])*4 + j
		}
	}
	for i, at := range []int{51, 50, 49, 48, 55, 54, 53, 52} {
		selectors[31-i] = int(ctx[at])
	}
	for i, at := range []int{43, 36, 37} {
		for j := 0; j < 4; j++ {
			selectors[32+i*4+j] = int(ctx[at])*4 + j
		}
	}
	for dst, src := range selectors {
		at := 96 + dst
		if dst >= 32 {
			if format == 4 {
				break
			}
			at = 84 + dst - 32
		}
		mask := ctx[at]
		if mask == 0 {
			continue
		}
		op := tagExtract{src: src, dst: dst, size: 1, kind: tagDerived, mask: mask}
		switch {
		case mask & ^selectorMask(src) != 0:
			op.kind = tagLegacy
		case src < 6:
			op.kind = tagCopy
			op.src = 8 + src
		case src < 8:
			op.kind = tagCopy // EtherType is at byte 6 in both layouts.
		case src >= 32 && src < 38:
			op.kind = tagCopy
			op.src = src - 32
		case src >= 256 && src < 260:
			op.kind = tagIPv4
			op.src = 44 + src - 256
		case src >= 260 && src < 264:
			op.kind = tagIPv4
			op.src = 60 + src - 260
		case src >= 272 && src < 288:
			op.kind = tagIPv6
			op.src = 48 + src - 272
		case src >= 304 && src < 320:
			op.kind = tagIPv6
			op.src = 32 + src - 304
		case src >= 96 && src < 100:
			op.kind = tagPorts
			op.src = 20 + src - 96
		case src >= 568 && src < 600:
			offsets := [8]int{212, 208, 220, 216, 228, 224, 236, 232}
			op.kind = tagCopy
			op.src = offsets[(src-568)/4] + (src-568)%4
		}
		if n := len(p.ops); n > 0 && op.kind <= tagPorts && mask == 0xff {
			last := &p.ops[n-1]
			if last.kind == op.kind && last.mask == 0xff && last.src+last.size == op.src && last.dst+last.size == dst {
				last.size++
				continue
			}
		}
		p.ops = append(p.ops, op)
	}
	return p
}

var tagFields = struct{ family, proto, frag, dscp, ecn, ttl, svlan, cvlan, source, icmpType, icmpCode, icmp6Type, icmp6Code wireField }{
	field("fte_match_set_lyr_2_4", "ip_version"), field("fte_match_set_lyr_2_4", "ip_protocol"),
	field("fte_match_set_lyr_2_4", "frag"), field("fte_match_set_lyr_2_4", "ip_dscp"),
	field("fte_match_set_lyr_2_4", "ip_ecn"), field("fte_match_set_lyr_2_4", "ttl_hoplimit"),
	field("fte_match_set_lyr_2_4", "svlan_tag"), field("fte_match_set_lyr_2_4", "cvlan_tag"),
	field("fte_match_set_misc", "source_port"), field("fte_match_set_misc3", "icmp_type"),
	field("fte_match_set_misc3", "icmp_code"), field("fte_match_set_misc3", "icmpv6_type"), field("fte_match_set_misc3", "icmpv6_code"),
}

func (m *Model) selectTagFormat(def *hwsLeaf, match [512]byte, format byte) ([44]byte, error) {
	if def == nil || (format != 4 && format != 5) || format == 4 && !allZero(def.context[84:96]) {
		return m.selectTagFormatLegacy(def, match, format)
	}
	// Firmware ID0 uses a fresh trivial definer on each lookup. An empty
	// mask needs no extraction plan (or packet fields), even for opaque selectors.
	if allZero(def.context[96:128]) && (format == 4 || allZero(def.context[84:96])) {
		return [44]byte{}, nil
	}
	p := def.tagPlans[format-4]
	if p == nil || p.context != def.context {
		p = compileTagPlan(def.context, format)
		def.tagPlans[format-4] = p
	}
	var tag [44]byte
	family := getField(match[:], tagFields.family)
	proto := getField(match[:], tagFields.proto)
	var gvmi uint16
	var gvmiReady bool
	for _, op := range p.ops {
		src := op.src
		switch op.kind {
		case tagLegacy:
			return m.selectTagFormatLegacy(def, match, format)
		case tagIPv4:
			if family != 4 {
				continue
			}
		case tagIPv6:
			if family != 6 {
				continue
			}
		case tagPorts:
			if proto == 17 {
				src += 8
			} else if proto != 6 {
				continue
			}
		case tagDerived:
			var v byte
			switch src {
			case 8:
				v = byte(getField(match[:], tagFields.frag)&0xff) << 4
			case 9, 12, 25, 28:
				at := 0
				if src >= 16 {
					at = 128
				}
				header := match[at : at+64]
				l3, bwc, ext := tagHeaderTypes(header)
				if src == 12 || src == 28 {
					v = ext << 4
				} else {
					v = l3<<4 | bwc<<2
				}
				if src == 9 {
					if getField(match[:], tagFields.svlan) != 0 {
						v |= 1
					} else if getField(match[:], tagFields.cvlan) != 0 {
						v |= 2
					}
				}
			case 57:
				if family == 4 || family == 6 {
					v = byte((getField(match[:], tagFields.dscp)<<2 | getField(match[:], tagFields.ecn)) & 0xff)
				}
			case 58:
				if family == 4 || family == 6 {
					v = byte(getField(match[:], tagFields.ttl) & 0xff)
				}
			case 59:
				if family == 4 || family == 6 {
					v = byte(proto & 0xff)
				}
			case 114, 115:
				if !gvmiReady {
					var known bool
					gvmi, known = m.sourceGVMI(uint16(getField(match[64:], tagFields.source) & 0xffff))
					if !known {
						return m.selectTagFormatLegacy(def, match, format)
					}
					gvmiReady = true
				}
				if src == 114 {
					v = byte(gvmi >> 8)
				} else {
					v = byte(gvmi)
				}
			case 376, 377:
				switch {
				case (family == 4 || family == 6) && proto == 6:
					v = match[260+src-376] // #nosec G602 -- this case restricts src to 376 or 377, indexing bytes 260 or 261 of the 512-byte match.
				case family == 4 && proto == 1:
					f := tagFields.icmpType
					if src == 377 {
						f = tagFields.icmpCode
					}
					v = byte(getField(match[256:], f) & 0xff)
				case family == 6 && proto == 58:
					f := tagFields.icmp6Type
					if src == 377 {
						f = tagFields.icmp6Code
					}
					v = byte(getField(match[256:], f) & 0xff)
				}
			}
			tag[op.dst] = v & op.mask
			continue
		}
		if op.mask == 0xff {
			copy(tag[op.dst:op.dst+op.size], match[src:src+op.size])
		} else {
			tag[op.dst] = match[src] & op.mask
		}
	}
	return tag, nil
}

func tagHeaderTypes(header []byte) (l3, bwc, extended byte) {
	family := getField(header, tagFields.family)
	switch family {
	case 4:
		l3 = 1
	case 6:
		l3 = 2
	default:
		return
	}
	if getField(header, tagFields.frag) != 0 {
		return
	}
	switch getField(header, tagFields.proto) {
	case 6:
		bwc, extended = 1, 1
	case 17:
		bwc, extended = 2, 2
	case 50:
		bwc = 3
	case 1:
		if family == 4 {
			extended = 3
		}
	case 58:
		if family == 6 {
			extended = 3
		}
	}
	return
}
