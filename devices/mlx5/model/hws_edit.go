// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
)

// EtherType edits do not change IP or transport bytes/checksums. OFED
// pat_arg.c marks this structural field as requiring reparse; action.c puts
// its SET argument in WQE DW7 and requests STC_REPARSE_ALWAYS when needed.
type etherTypeEdit struct {
	value   uint16
	reparse bool
}

// Each packet evaluation owns its first edited copy. Caller buffers and
// other packets sharing a programmed rule are never changed in place.
type flowPacket struct {
	fdbRX       bool // Current FDB lookup direction after explicit RX jump; copied by fanout.
	budget      *int // Shared table-visit bound for FDB replication.
	flowTag     uint32
	registerB   uint32
	registerA   uint32
	frame       []byte
	owned       bool
	parsed      bool
	etherTypeAt int
}

func (p *flowPacket) setEtherType(edit etherTypeEdit, match *[512]byte) bool {
	if len(p.frame) < 14 {
		return false
	}
	if !p.parsed {
		if !p.locateEtherType() {
			return false
		}
		p.parsed = true
	}
	if !p.owned {
		p.frame = bytes.Clone(p.frame)
		p.owned = true
	}
	binary.BigEndian.PutUint16(p.frame[p.etherTypeAt:p.etherTypeAt+2], edit.value)
	if edit.reparse {
		return p.refresh(match)
	}
	return true
}

// Keep the parser's field location until a reparse. A structural SET followed
// by IGNORE must not silently change where a later SET addresses that field.
func (p *flowPacket) locateEtherType() bool {
	if len(p.frame) < 14 {
		return false
	}
	p.etherTypeAt = 12
	if ether := binary.BigEndian.Uint16(p.frame[12:14]); ether == 0x8100 || ether == 0x88a8 {
		if len(p.frame) < 18 {
			return false
		}
		p.etherTypeAt = 16
	}
	return true
}

// refresh reparses packet headers only; ingress metadata belongs to the
// packet's switch identity and survives every static or dynamic reparse.
func (p *flowPacket) refresh(match *[512]byte) bool {
	if !p.locateEtherType() {
		return false
	}
	p.parsed = true
	parsed := packetMatch(p.frame)
	copy(match[:64], parsed[:64])
	copy(match[128:192], parsed[128:192])
	for _, name := range []string{"outer_tcp_seq_num", "icmp_type", "icmp_code", "icmpv6_type", "icmpv6_code"} {
		set(match[256:], "fte_match_set_misc3", name, get(parsed[256:], "fte_match_set_misc3", name))
	}
	set(match[64:], "fte_match_set_misc", "inner_esp_spi", get(parsed[64:], "fte_match_set_misc", "inner_esp_spi"))
	set(match[64:], "fte_match_set_misc", "outer_esp_spi", get(parsed[64:], "fte_match_set_misc", "outer_esp_spi"))
	return true
}
