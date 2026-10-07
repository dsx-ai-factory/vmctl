// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"testing"
)

func copyBackPattern(t *testing.T, uid uint16) []byte {
	t.Helper()
	ops, err := hex.DecodeString("30550010011e0000104700080000000030551808011c0000600000000000000030560000001000003053000000140000211e001000000000")
	if err != nil {
		t.Fatal(err)
	}
	in := hwsRequest(uid, hwsPattern, 0, 560)
	in[32] = 7
	copy(in[48:], ops)
	return in
}
func copyBackArguments() []byte {
	args := make([]byte, 64)
	binary.BigEndian.PutUint32(args[12:], 64)
	binary.BigEndian.PutUint32(args[52:], 0xffffffec)
	return args
}
func copyBackInput(t *testing.T, tcp bool) ([]byte, [512]byte, []byte) {
	t.Helper()
	original := patternUDP(t)
	if tcp {
		original[23] = 6
		original[46] = 0x50
	}
	patternReviewRepair(original)
	p := flowPacket{frame: original}
	match := packetMatch(original)
	binary.BigEndian.PutUint32(match[236:], 0x12345678)
	for _, edit := range []*patternEdit{chainReviewPattern(firstPattern(t, 0), make([]byte, 128)), chainReviewPattern(replacementPattern(0), replacementArgs()), chainReviewPattern(protocolPattern(0), make([]byte, 64))} {
		if !p.applyPattern(edit, &match) || !p.refresh(&match) {
			t.Fatal("prior stage failed")
		}
	}
	return p.frame, match, original
}
func copyBackExpected(t *testing.T, original []byte) []byte {
	t.Helper()
	header, err := hex.DecodeString("6ea00000002811400064ff9b0000000000000000c00002010064ff9b0000000000000000c6336402")
	if err != nil {
		t.Fatal(err)
	}
	header[6] = original[23]
	expected := bytes.Clone(original[:14])
	binary.BigEndian.PutUint16(expected[12:], 0x86dd)
	expected = append(expected, header...)
	return append(expected, original[34:]...)
}
func copyBackTransportChecksum(frame []byte) uint16 {
	n := int(binary.BigEndian.Uint16(frame[18:20]))
	pseudo := bytes.Clone(frame[22:54])
	pseudo = append(pseudo, byte(n>>24), byte(n>>16), byte(n>>8), byte(n), 0, 0, 0, frame[20])
	pseudo = append(pseudo, frame[54:54+n]...)
	return patternReviewChecksum(pseudo)
}
func TestHWSPatternCopyBackQueued(t *testing.T) {
	for _, tcp := range []bool{false, true} {
		t.Run(fmt.Sprint(tcp), func(t *testing.T) {
			m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
			pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
			pat := mustCommand(t, m, 0xa00, copyBackPattern(t, uid))
			arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 1))
			sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
			st := stcModify(uid, sid, 5, 0x0e, 6, pat)
			binary.BigEndian.PutUint32(st[52:], arg)
			mustCommand(t, m, 0xa01, st)
			frame, match, original := copyBackInput(t, tcp)
			before := bytes.Clone(frame)
			args := copyBackArguments()
			w := argWQE(sq, arg+1, 0, 0)
			copy(w[64:], args)
			userPostGTA(t, m, mem, uar, sq, w)
			edit := gtaWQE(sq, rtc, 2, false, frame)
			binary.BigEndian.PutUint32(edit[20:], 3<<29)
			binary.BigEndian.PutUint32(edit[32:], 5)
			clear(edit[36:40])
			binary.BigEndian.PutUint32(edit[92:], 1)
			userPostGTA(t, m, mem, uar, sq, edit)
			mustCommand(t, m, 0x936, entryJump(0, root, group, target))
			var metadata [32]byte
			copy(metadata[:], match[208:240])
			forward := func() {
				t.Helper()
				if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame, metadata: &metadata}); err != nil {
					t.Fatal(err)
				}
			}
			forward()
			if len(link.tx) != 1 || !bytes.Equal(link.tx[0], copyBackExpected(t, original)) || !bytes.Equal(frame, before) {
				t.Fatalf("copy-back packet got%v", link.tx)
			}
			if copyBackTransportChecksum(link.tx[0]) != 0 {
				t.Fatal("independent IPv6 transport checksum")
			}
			// Slot1 is live: use nondefault hop limit without changing or reinstalling rule.
			args[15] = 99
			w = argWQE(sq, arg+1, 4, 0)
			copy(w[64:], args)
			userPostGTA(t, m, mem, uar, sq, w)
			forward()
			if len(link.tx) != 2 || link.tx[1][21] != 99 || copyBackTransportChecksum(link.tx[1]) != 0 {
				t.Fatal("runtime hop ARG")
			}
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 6, true, frame))
			forward()
			if len(link.tx) != 2 {
				t.Fatal("deleted copy-back remains")
			}
		})
	}
}
func TestHWSPatternCopyBackStateAndChecksums(t *testing.T) {
	for _, tcp := range []bool{false, true} {
		frame, match, original := copyBackInput(t, tcp)
		metadata := bytes.Clone(match[208:240])
		p := flowPacket{frame: frame}
		edit := chainReviewPattern(copyBackPattern(t, 0), copyBackArguments())
		if !p.applyPattern(edit, &match) || !bytes.Equal(p.frame, copyBackExpected(t, original)) || !bytes.Equal(match[208:240], metadata) {
			t.Fatal("copy-back state")
		}
		if get(match[:], "fte_match_set_lyr_2_4", "ip_dscp") != 0xea>>2 || get(match[:], "fte_match_set_lyr_2_4", "ip_ecn") != 0xea&3 || get(match[:], "fte_match_set_lyr_2_4", "ttl_hoplimit") != 64 || !bytes.Equal(match[32:64], p.frame[22:54]) {
			t.Fatal("parsed nonstructural fields stale")
		}
		if !p.refresh(&match) || get(match[:], "fte_match_set_lyr_2_4", "ttl_hoplimit") != 64 {
			t.Fatal("reparse lost hop limit")
		}
		frame, match, _ = copyBackInput(t, tcp)
		at := 60
		if tcp {
			at = 70
		}
		frame[at] ^= 1
		p = flowPacket{frame: frame}
		if !p.applyPattern(edit, &match) || copyBackTransportChecksum(p.frame) == 0 {
			t.Fatal("checksum error repaired")
		}
	}
	// With input checksum equal to the folded new-address sum, the delta
	// has a mathematical zero result. Derive this independently of checksumDelta.
	frame, match, _ := copyBackInput(t, false)
	suffixes := append(bytes.Clone(match[216:220]), match[228:232]...)
	input := ^patternReviewChecksum(suffixes)
	if input == 0 {
		t.Fatal("fixture requires nonzero UDP checksum")
	}
	binary.BigEndian.PutUint16(frame[60:62], input)
	p := flowPacket{frame: frame}
	if !p.applyPattern(chainReviewPattern(copyBackPattern(t, 0), copyBackArguments()), &match) || binary.BigEndian.Uint16(p.frame[60:62]) != 0xffff {
		t.Fatal("computed UDP zero not canonicalized")
	}

}
func TestHWSPatternCopyBackAtomicRejections(t *testing.T) {
	edit := chainReviewPattern(copyBackPattern(t, 0), copyBackArguments())
	for _, at := range []int{14, 18, 20, 21, 22, 26, 38, 42, 58, 60, 61} {
		frame, match, _ := copyBackInput(t, false)
		if at == 60 || at == 61 {
			clear(frame[60:62])
		} else {
			frame[at] ^= 1
		}
		before := bytes.Clone(frame)
		prior := match
		p := flowPacket{frame: frame}
		if p.applyPattern(edit, &match) || !bytes.Equal(p.frame, before) || match != prior {
			t.Fatalf("invalid packet at%d mutated", at)
		}
	}
	for _, add := range []uint32{0, 0xfffffff0, 0x7fffffff} {
		frame, match, _ := copyBackInput(t, false)
		before := bytes.Clone(frame)
		args := copyBackArguments()
		binary.BigEndian.PutUint32(args[52:], add)
		p := flowPacket{frame: frame}
		if p.applyPattern(chainReviewPattern(copyBackPattern(t, 0), args), &match) || !bytes.Equal(p.frame, before) {
			t.Fatal("invalid final length accepted")
		}
	}
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for i := 0; i < 7; i++ {
		bad := copyBackPattern(t, uid)
		bad[48+i*8] ^= 1
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	bad := copyBackPattern(t, uid)
	bad[32] = 6
	clear(bad[96:])
	ownerStatus(t, m, 0xa00, bad, 16, 3)
}

func TestHWSPacketMatchHopLimitReparse(t *testing.T) {
	for _, v6 := range []bool{false, true} {
		for _, tagged := range []bool{false, true} {
			frame := patternUDP(t)
			ip := 14
			hop := byte(213)
			if v6 {
				frame = copyBackExpected(t, frame)
				frame[21] = hop
			} else {
				frame[22] = hop
			}
			if tagged {
				tag := append(bytes.Clone(frame[:12]), 0x88, 0xa8, 0x12, 0x34)
				frame = append(tag, frame[12:]...)
				ip = 18
			}
			match := packetMatch(frame)
			if get(match[:], "fte_match_set_lyr_2_4", "ttl_hoplimit") != uint64(hop) {
				t.Fatal("wrong parsed TTL/hop-limit")
			}
			min := ip + 20
			if v6 {
				min = ip + 40
			}
			for _, n := range []int{0, 13, min - 1} {
				short := packetMatch(frame[:n])
				if get(short[:], "fte_match_set_lyr_2_4", "ttl_hoplimit") != 0 {
					t.Fatal("truncated header supplied hop limit")
				}
			}
			p := flowPacket{frame: frame}
			binary.BigEndian.PutUint32(match[236:], 0x12345678)
			if !p.refresh(&match) || get(match[:], "fte_match_set_lyr_2_4", "ttl_hoplimit") != uint64(hop) || binary.BigEndian.Uint32(match[236:]) != 0x12345678 {
				t.Fatal("reparse hop/metadata")
			}
		}
	}
}
