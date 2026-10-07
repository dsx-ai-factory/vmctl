// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"os"
	"testing"
)

func capturedICMPDefiner(t *testing.T) *hwsLeaf {
	t.Helper()
	data, err := os.ReadFile("testdata/selectors/vendor-definer-30.hex")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := hex.DecodeString(string(bytes.TrimSpace(data)))
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) != 128 {
		t.Fatalf("descriptor length=%d", len(raw))
	}
	d := &hwsLeaf{}
	copy(d.context[:], raw)
	return d
}
func icmpSelectorFrame(v6 bool, typ, code byte) []byte {
	b := tupleFrame58(v6, false)
	l4 := 34
	if v6 {
		l4 = 54
		b[20] = 58
	} else {
		b[23] = 1
	}
	clear(b[l4:])
	b[l4], b[l4+1] = typ, code
	return b
}
func TestCapturedICMPSelectorQueue(t *testing.T) {
	m, mem, link, sq, rtc, table := gtaFixture(t)
	d := capturedICMPDefiner(t)
	req := hwsRequest(0, hwsDefiner, 0, 144)
	copy(req[16:], d.context[:])
	did := mustCommand(t, m, 0xa00, req)
	r := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
	binary.BigEndian.PutUint32(r.context[28:32], did)
	frame := icmpSelectorFrame(true, 135, 0)
	// Literal tag for the captured descriptor and this Ethernet/IPv6 NS frame.
	var want [44]byte
	want[8] = 135
	want[13] = 0x20
	want[18] = 0x86
	want[19] = 0xdd
	want[24] = 0x30
	want[25] = 2
	want[30] = 2
	want[31] = 58
	tag, err := m.selectTag(d, packetMatch(frame))
	if err != nil || tag != want {
		t.Fatalf("captured tag=%x want=%x error=%v", tag, want, err)
	}
	w := gtaWQE(sq, rtc, 0, false, frame)
	copy(w[96:], want[:])
	postGTA(t, m, mem, sq, w)
	if mem.data[0x4003f]>>4 == 0xd {
		t.Fatal("captured ICMP selector rejected by GTA")
	}
	gtaRoot(t, m, table)
	for _, typ := range []byte{135, 136, 135} {
		before := len(link.tx)
		if _, err := m.forwardSwitch(switchPacket{frame: icmpSelectorFrame(true, typ, 0)}); err != nil {
			t.Fatal(err)
		}
		if (len(link.tx) == before+1) != (typ == 135) {
			t.Fatalf("type%d selected wrong rule", typ)
		}
	}
	w = gtaWQE(sq, rtc, 2, true, frame)
	copy(w[96:], want[:])
	postGTA(t, m, mem, sq, w)
	before := len(link.tx)
	if _, err := m.forwardSwitch(switchPacket{frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != before {
		t.Fatal("deleted ICMP rule still forwards")
	}
}

func TestTCPICMPSelectorParsing(t *testing.T) {
	m, _ := sfManager(t)
	d := capturedICMPDefiner(t)
	clear(d.context[96:])
	d.context[104], d.context[105] = 0xff, 0xff
	for _, v6 := range []bool{false, true} {
		frame := icmpSelectorFrame(v6, 135, 7)
		check := func(name string, frame []byte, want [2]byte) {
			t.Helper()
			tag, err := m.selectTag(d, packetMatch(frame))
			if err != nil || tag[8] != want[0] || tag[9] != want[1] {
				t.Fatalf("%s IPv6=%v tag=%x want=%x error=%v", name, v6, tag[8:10], want, err)
			}
		}
		check("ICMP", frame, [2]byte{135, 7})
		check("truncated", frame[:len(frame)-20], [2]byte{})
		short := bytes.Clone(frame)
		if v6 {
			binary.BigEndian.PutUint16(short[18:20], 4)
		} else {
			binary.BigEndian.PutUint16(short[16:18], 24)
		}
		check("padding outside IP", short, [2]byte{})
		wrong := bytes.Clone(frame)
		if v6 {
			wrong[20] = 1
		} else {
			wrong[23] = 58
		}
		check("wrong family", wrong, [2]byte{})
		fragment := bytes.Clone(frame)
		if v6 {
			fragment[20] = 44
		} else {
			fragment[20] = 0x20
		}
		check("fragment", fragment, [2]byte{})
		vlan := append(bytes.Clone(frame[:12]), 0x81, 0, 0, 1)
		vlan = append(vlan, frame[12:]...)
		check("VLAN", vlan, [2]byte{135, 7})
		if !v6 {
			options := append(bytes.Clone(frame[:34]), 0, 0, 0, 0)
			options = append(options, frame[34:]...)
			options[14] = 0x46
			binary.BigEndian.PutUint16(options[16:18], 48)
			check("IPv4 options", options, [2]byte{135, 7})
		}
		tcp := tupleFrame58(v6, true)
		l4 := 34
		if v6 {
			l4 = 54
		}
		binary.BigEndian.PutUint32(tcp[l4+4:l4+8], 0x12345678)
		check("TCP sequence", tcp, [2]byte{0x12, 0x34})
		check("UDP", tupleFrame58(v6, false), [2]byte{})
		match := packetMatch(frame)
		for i := 208; i < 240; i++ {
			match[i] = 0xa5
		}
		p := &flowPacket{frame: tcp}
		if !p.refresh(&match) {
			t.Fatal("refresh failed")
		}
		tag, err := m.selectTag(d, match)
		if err != nil || tag[8] != 0x12 || tag[9] != 0x34 {
			t.Fatalf("refresh TCP: %x %v", tag, err)
		}
		p.frame = tupleFrame58(v6, false)
		if !p.refresh(&match) {
			t.Fatal("refresh failed")
		}
		if get(match[256:], "fte_match_set_misc3", "outer_tcp_seq_num") != 0 || get(match[256:], "fte_match_set_misc3", "icmp_type") != 0 || get(match[256:], "fte_match_set_misc3", "icmpv6_type") != 0 {
			t.Fatal("stale parser fields")
		}
		if !bytes.Equal(match[208:240], bytes.Repeat([]byte{0xa5}, 32)) {
			t.Fatal("refresh changed metadata")
		}
	}
	for _, offset := range []int{378, 379, 380} {
		if selectorMask(offset) != 0 {
			t.Fatalf("unsupported byte %d advertised", offset)
		}
	}
}
