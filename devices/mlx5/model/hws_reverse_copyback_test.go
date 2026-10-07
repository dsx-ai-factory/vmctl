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

func reverseCopyBackPattern(t *testing.T, uid uint16) []byte {
	t.Helper()
	raw, err := hex.DecodeString("30550010011d0000100a00080000000030551a060006000060000000000000003055180200730000600000000000000030560000001500003053000000160000211d001000000000")
	if err != nil {
		t.Fatal(err)
	}
	in := hwsRequest(uid, hwsPattern, 0, 560)
	in[32] = 9
	copy(in[48:], raw)
	return in
}
func reverseCopyBackArgs() []byte {
	args := make([]byte, 128)
	binary.BigEndian.PutUint32(args[12:], 64)
	binary.BigEndian.PutUint32(args[68:], 20)
	return args
}
func reverseTranslationExpected(t *testing.T, plain []byte, ttl byte) []byte {
	t.Helper()
	header, err := hex.DecodeString("45ab003c0000400040110000c0000201c6336402")
	if err != nil {
		t.Fatal(err)
	}
	header[8], header[9] = ttl, plain[20]
	expected := bytes.Clone(plain[:14])
	binary.BigEndian.PutUint16(expected[12:], 0x800)
	expected = append(expected, header...)
	expected = append(expected, plain[54:]...)
	patternReviewRepair(expected)
	return expected
}
func reverseCopyBackInput(t *testing.T, tcp bool) ([]byte, [512]byte) {
	t.Helper()
	frame, match := reverseSavedInput(t, tcp)
	p := flowPacket{frame: frame}
	for _, e := range []*patternEdit{chainReviewPattern(reverseReplacementPattern(0), reverseReplacementArgs()), chainReviewPattern(protocolPattern(0), make([]byte, 64))} {
		if !p.applyPattern(e, &match) || !p.refresh(&match) {
			t.Fatal("reverse fixture")
		}
	}
	return p.frame, match
}

// Four independently queued STEs, real queued ARG writes, kernel-authorized
// entry, and shared packet execution through all reverse stages. The pattern
// bytes are predictions from the actual binary, not live-capture evidence.
func TestHWSReverseNAT64QueuedCompleteChain(t *testing.T) {
	for _, tcp := range []bool{false, true} {
		for _, tag := range []uint16{0, 0x8100, 0x88a8} {
			t.Run(fmt.Sprintf("tcp%v/tag%x", tcp, tag), func(t *testing.T) {
				m, mem, link, uid, uar, sq, oldRTC, target, root, group := userEntryFixture(t)
				pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
				st := hwsRequest(uid, hwsSTC, 0, 144)
				st[12], st[33] = 4, 0xb
				sid := mustCommand(t, m, 0xa00, st)
				for i, pos := range []byte{0, 3, 5, 6, 7} {
					action := byte(0)
					if i == 1 {
						action = 0x86
					}
					mustCommand(t, m, 0xa01, stcModify(uid, sid, uint32(i), action, pos, 0))
				}
				tables := []uint32{target, graphTable(t, m, uid, 2, true), graphTable(t, m, uid, 3, true), graphTable(t, m, uid, 4, true)}
				rtcs := make([]uint32, 4)
				for i := range rtcs {
					ri := hwsRequest(uid, hwsRTC, 0, 144)
					copy(ri[16:], m.hwsLeaves[resourceKey{hwsRTC, oldRTC}].context[:])
					binary.BigEndian.PutUint32(ri[48:], sid)
					rtcs[i] = mustCommand(t, m, 0xa00, ri)
					mustCommand(t, m, 0x93c, rtcBind(uid, tables[i], 0, rtcs[i]))
				}
				patterns := [][]byte{reverseSavePattern(t, uid), reverseReplacementPattern(uid), protocolPattern(uid), reverseCopyBackPattern(t, uid)}
				args := [][]byte{make([]byte, 128), reverseReplacementArgs(), make([]byte, 64), reverseCopyBackArgs()}
				offsets := []uint32{2, 1, 1, 2}
				argIDs := make([]uint32, 4)
				index := uint16(0)
				post := func(w []byte) {
					t.Helper()
					binary.BigEndian.PutUint16(w[1:3], index)
					userPostGTA(t, m, mem, uar, sq, w)
					index += 2
					binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
				}
				for i := range patterns {
					pat := mustCommand(t, m, 0xa00, patterns[i])
					log := byte(1)
					if len(args[i]) == 128 {
						log = 2
					}
					argIDs[i] = mustCommand(t, m, 0xa00, argRequest(uid, pd, log))
					desc := stcModify(uid, sid, uint32(5+i), 0x0e, 6, pat)
					binary.BigEndian.PutUint32(desc[52:], argIDs[i])
					if i == 1 || i == 2 {
						desc[32] = 2
					}
					mustCommand(t, m, 0xa01, desc)
					for chunk := 0; chunk < len(args[i])/64; chunk++ {
						w := argWQE(sq, argIDs[i]+offsets[i]+uint32(chunk), 0, 0)
						copy(w[64:], args[i][chunk*64:(chunk+1)*64])
						post(w)
					}
					if i < 3 {
						mustCommand(t, m, 0xa01, stcModify(uid, sid, uint32(9+i), 0x82, 3, tables[i+1]))
					}
				}
				plain := reverseSaveFrame(t, tcp)
				wrap := func(f []byte) []byte {
					out := bytes.Clone(f)
					if tag != 0 {
						out = append(bytes.Clone(f[:12]), byte(tag>>8), byte(tag), 0x12, 0x34)
						out = append(out, f[12:]...)
					}
					return append(out, 0xab, 0xcd, 0xef)
				}
				frame := wrap(plain)
				before := bytes.Clone(frame)
				for i := range rtcs {
					w := gtaWQE(sq, rtcs[i], 0, false, frame)
					binary.BigEndian.PutUint32(w[20:], 3<<29)
					if i < 3 {
						binary.BigEndian.PutUint32(w[24:], uint32(9+i))
					}
					binary.BigEndian.PutUint32(w[32:], uint32(5+i))
					clear(w[36:40])
					binary.BigEndian.PutUint32(w[92:], offsets[i])
					post(w)
				}
				mustCommand(t, m, 0x936, entryJump(0, root, group, target))
				forward := func() {
					t.Helper()
					if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
						t.Fatal(err)
					}
				}
				forward()
				expected := wrap(reverseTranslationExpected(t, plain, 64))
				if len(link.tx) != 1 || !bytes.Equal(link.tx[0], expected) || !bytes.Equal(frame, before) {
					t.Fatalf("complete queued reverse translation tcp%v tag%x packets%d", tcp, tag, len(link.tx))
				}
				// Independent full checksums use the untagged expected transport/header;
				// byte equality above proves those exact results reached the packet link.
				oracle := reverseTranslationExpected(t, plain, 64)
				if patternReviewChecksum(oracle[14:34]) != 0 || patternReviewTransport(oracle) != 0 {
					t.Fatal("independent checksum oracle")
				}
				args[3][15] = 99
				w := argWQE(sq, argIDs[3]+offsets[3], 0, 0)
				copy(w[64:], args[3][:64])
				post(w)
				forward()
				if len(link.tx) != 2 || !bytes.Equal(link.tx[1], wrap(reverseTranslationExpected(t, plain, 99))) {
					t.Fatal("live ARG TTL update")
				}
				post(gtaWQE(sq, rtcs[3], 0, true, frame))
				forward()
				if len(link.tx) != 2 {
					t.Fatal("deleted final stage forwarded")
				}
			})
		}
	}
}
func TestHWSPatternReverseCopyBackStateAndChecksums(t *testing.T) {
	edit := chainReviewPattern(reverseCopyBackPattern(t, 0), reverseCopyBackArgs())
	for _, tcp := range []bool{false, true} {
		frame, match := reverseCopyBackInput(t, tcp)
		before := bytes.Clone(frame)
		metadata := bytes.Clone(match[208:240])
		p := flowPacket{frame: frame}
		if !p.applyPattern(edit, &match) || !bytes.Equal(p.frame, reverseTranslationExpected(t, reverseSaveFrame(t, tcp), 64)) || !bytes.Equal(frame, before) || !bytes.Equal(match[208:240], metadata) {
			t.Fatal("reverse copy-back state")
		}
		if get(match[:], "fte_match_set_lyr_2_4", "ip_dscp") != 0xab>>2 || get(match[:], "fte_match_set_lyr_2_4", "ip_ecn") != 0xab&3 || get(match[:], "fte_match_set_lyr_2_4", "ttl_hoplimit") != 64 || binary.BigEndian.Uint32(match[44:]) != 0xc0000201 || binary.BigEndian.Uint32(match[60:]) != 0xc6336402 {
			t.Fatal("reverse parsed fields")
		}
		if !p.refresh(&match) || !bytes.Equal(match[208:240], metadata) || patternReviewChecksum(p.frame[14:34]) != 0 || patternReviewTransport(p.frame) != 0 {
			t.Fatal("reverse reparse/checksums")
		}
		frame, match = reverseCopyBackInput(t, tcp)
		at := 40
		if tcp {
			at = 50
		}
		frame[at] ^= 1
		p = flowPacket{frame: frame}
		if !p.applyPattern(edit, &match) || patternReviewTransport(p.frame) == 0 || patternReviewChecksum(p.frame[14:34]) != 0 {
			t.Fatal("bad L4 checksum repaired or IP checksum broken")
		}
	}
	frame, match := reverseCopyBackInput(t, false)
	suffixes := append(bytes.Clone(match[216:220]), match[228:232]...)
	binary.BigEndian.PutUint16(frame[40:], ^patternReviewChecksum(suffixes))
	p := flowPacket{frame: frame}
	if !p.applyPattern(edit, &match) || binary.BigEndian.Uint16(p.frame[40:42]) != 0xffff {
		t.Fatal("computed UDP zero encoding")
	}
}
func TestHWSPatternReverseCopyBackAtomicBounds(t *testing.T) {
	edit := chainReviewPattern(reverseCopyBackPattern(t, 0), reverseCopyBackArgs())
	for _, at := range []int{14, 15, 16, 18, 20, 21, 22, 23, 24, 26, 33, 38, 40} {
		frame, match := reverseCopyBackInput(t, false)
		if at == 40 {
			clear(frame[40:42])
		} else {
			frame[at] ^= 1
		}
		before := bytes.Clone(frame)
		prior := match
		p := flowPacket{frame: frame}
		if p.applyPattern(edit, &match) || match != prior || !bytes.Equal(p.frame, before) {
			t.Fatalf("invalid reverse copyback at%d mutated", at)
		}
	}
	for _, add := range []uint32{0, 19, 21, 0xffffffff} {
		frame, match := reverseCopyBackInput(t, false)
		args := reverseCopyBackArgs()
		binary.BigEndian.PutUint32(args[68:], add)
		p := flowPacket{frame: frame}
		if p.applyPattern(chainReviewPattern(reverseCopyBackPattern(t, 0), args), &match) {
			t.Fatal("unsupported final total length")
		}
	}
	frame, match := reverseCopyBackInput(t, false)
	for _, n := range []int{0, 13, 33, 40, len(frame) - 1} {
		p := flowPacket{frame: frame[:n]}
		if p.applyPattern(edit, &match) {
			t.Fatal("truncated reverse copyback")
		}
	}
	p := flowPacket{frame: frame}
	if p.applyPattern(chainReviewPattern(reverseCopyBackPattern(t, 0), make([]byte, 71)), &match) {
		t.Fatal("short ARG extent")
	}
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for i := 0; i < 9; i++ {
		bad := reverseCopyBackPattern(t, uid)
		bad[48+i*8] ^= 1
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	bad := reverseCopyBackPattern(t, uid)
	bad[32] = 8
	clear(bad[112:])
	ownerStatus(t, m, 0xa00, bad, 16, 3)
}
