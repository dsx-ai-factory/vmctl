// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// Full Internet checksum oracle, independent of the incremental edit code.
func patternReviewChecksum(data []byte) uint16 {
	var sum uint64
	for i := 0; i < len(data); i += 2 {
		word := uint16(data[i]) << 8
		if i+1 < len(data) {
			word |= uint16(data[i+1])
		}
		sum += uint64(word)
	}
	for sum > 65535 {
		sum = (sum & 65535) + (sum >> 16)
	}
	return ^uint16(sum)
}
func patternReviewTransport(frame []byte) uint16 {
	n := int(binary.BigEndian.Uint16(frame[16:18])) - 20
	pseudo := append([]byte(nil), frame[26:34]...)
	pseudo = append(pseudo, 0, frame[23], byte(n>>8), byte(n))
	pseudo = append(pseudo, frame[34:34+n]...)
	return patternReviewChecksum(pseudo)
}
func patternReviewRepair(frame []byte) {
	clear(frame[24:26])
	binary.BigEndian.PutUint16(frame[24:26], patternReviewChecksum(frame[14:34]))
	at := 40
	if frame[23] == 6 {
		at = 50
	}
	clear(frame[at : at+2])
	c := patternReviewTransport(frame)
	if frame[23] == 17 && c == 0 {
		c = 0xffff
	}
	binary.BigEndian.PutUint16(frame[at:at+2], c)
}
func patternReviewEdit(ops [][8]byte, values ...uint32) *patternEdit {
	arg := make([]byte, 128)
	for i, v := range values {
		binary.BigEndian.PutUint32(arg[i*8+4:], v)
	}
	return &patternEdit{pattern: &hwsLeaf{pattern: ops}, argument: &hwsLeaf{argData: arg}}
}
func TestHWSPatternReviewTCPAndPartialAddress(t *testing.T) {
	for _, tcp := range []bool{false, true} {
		name := "udp"
		if tcp {
			name = "tcp"
		}
		t.Run(name, func(t *testing.T) {
			frame := patternUDP(t)
			if tcp {
				frame[23] = 6
				frame[46] = 0x50
			}
			patternReviewRepair(frame)
			original := bytes.Clone(frame)
			// Change the middle octet of SIP and low nibble of DIP. High operand
			// bits deliberately do not fit the selected fields.
			ops := [][8]byte{{0x10, 0x15, 8, 8}, {0x10, 0x16, 0, 4}}
			for _, op := range ops {
				if !validPatternOp(op) {
					t.Fatal("valid partial SET rejected")
				}
			}
			p := flowPacket{frame: frame}
			match := packetMatch(frame)
			binary.BigEndian.PutUint32(match[236:], 0x12345678)
			if !p.applyPattern(patternReviewEdit(ops, 0xdeadbeab, 0xfffffffd), &match) {
				t.Fatal("partial SET failed")
			}
			expected := bytes.Clone(original)
			expected[28] = 0xab
			expected[33] = 0x0d
			patternReviewRepair(expected)
			if !bytes.Equal(p.frame, expected) || !bytes.Equal(frame, original) {
				t.Fatalf("partial edit/checksum mismatch\ngot %x\nwant%x", p.frame, expected)
			}
			if patternReviewChecksum(p.frame[14:34]) != 0 || patternReviewTransport(p.frame) != 0 {
				t.Fatal("full checksum invalid")
			}
			if binary.BigEndian.Uint32(match[44:]) != 0xc000ab01 || binary.BigEndian.Uint32(match[60:]) != 0xc633640d || binary.BigEndian.Uint32(match[236:]) != 0x12345678 {
				t.Fatal("parsed address or C0 changed incorrectly")
			}
		})
	}
}
func TestHWSPatternReviewUDPChecksumZeros(t *testing.T) {
	ops := [][8]byte{{0x10, 0x15, 0, 0}, {0x10, 0x16, 0, 0}}
	t.Run("omitted", func(t *testing.T) {
		frame := patternUDP(t)
		clear(frame[40:42])
		p := flowPacket{frame: frame}
		match := packetMatch(frame)
		if !p.applyPattern(patternReviewEdit(ops, 0, 0), &match) || binary.BigEndian.Uint16(p.frame[40:42]) != 0 {
			t.Fatal("omitted checksum acquired a value")
		}
		expected := bytes.Clone(frame)
		clear(expected[26:34])
		clear(expected[24:26])
		binary.BigEndian.PutUint16(expected[24:26], patternReviewChecksum(expected[14:34]))
		if !bytes.Equal(p.frame, expected) {
			t.Fatal("omitted-checksum packet bytes differ")
		}
	})
	t.Run("computed-zero", func(t *testing.T) {
		frame := patternUDP(t)
		// Choose a payload word so the complete zero-address pseudoheader and
		// UDP segment sum to 0xffff. Search uses only full checksum evaluation.
		future := bytes.Clone(frame)
		clear(future[26:34])
		clear(future[40:42])
		found := false
		for word := 0; word <= 65535; word++ {
			binary.BigEndian.PutUint16(future[42:44], uint16(word))
			if patternReviewTransport(future) == 0 {
				found = true
				break
			}
		}
		if !found {
			t.Fatal("no checksum-zero fixture")
		}
		copy(frame[42:44], future[42:44])
		patternReviewRepair(frame)
		if binary.BigEndian.Uint16(frame[40:42]) == 0 {
			t.Fatal("fixture checksum omitted")
		}
		p := flowPacket{frame: frame}
		match := packetMatch(frame)
		if !p.applyPattern(patternReviewEdit(ops, 0, 0), &match) {
			t.Fatal("zero-result edit failed")
		}
		patternReviewRepair(future)
		if binary.BigEndian.Uint16(p.frame[40:42]) != 0xffff || !bytes.Equal(p.frame, future) || patternReviewTransport(p.frame) != 0 {
			t.Fatal("computed UDP zero not encoded as ffff")
		}
	})
}
func TestHWSPatternReviewQueuedInteriorARG(t *testing.T) {
	m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
	pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
	pat := mustCommand(t, m, 0xa00, firstPattern(t, uid))
	arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 3))
	sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
	st := stcModify(uid, sid, 5, 0x0e, 6, pat)
	binary.BigEndian.PutUint32(st[52:], arg+1)
	mustCommand(t, m, 0xa01, st)
	// STC interior base +1, DW7 +2: actions start at allocation slot3;
	// operand slots9/10 live in slot4, not slots2 or3.
	userPostGTA(t, m, mem, uar, sq, argWQE(sq, arg+2, 0, 0xee))
	userPostGTA(t, m, mem, uar, sq, argWQE(sq, arg+3, 2, 0xdd))
	w := argWQE(sq, arg+4, 4, 0)
	binary.BigEndian.PutUint32(w[76:], 0x01020304)
	binary.BigEndian.PutUint32(w[84:], 0x05060708)
	userPostGTA(t, m, mem, uar, sq, w)
	frame := patternUDP(t)
	edit := gtaWQE(sq, rtc, 6, false, frame)
	binary.BigEndian.PutUint32(edit[20:], 3<<29)
	binary.BigEndian.PutUint32(edit[32:], 5)
	clear(edit[36:40])
	binary.BigEndian.PutUint32(edit[92:], 2)
	userPostGTA(t, m, mem, uar, sq, edit)
	mustCommand(t, m, 0x936, entryJump(0, root, group, target))
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	expected := bytes.Clone(frame)
	copy(expected[26:34], []byte{1, 2, 3, 4, 5, 6, 7, 8})
	patternReviewRepair(expected)
	if len(link.tx) != 1 {
		t.Fatalf("packets=%d", len(link.tx))
	}
	if !bytes.Equal(link.tx[0], expected) {
		t.Fatalf("interior ARG indexing\ngot %x\nwant%x", link.tx[0], expected)
	}
}
