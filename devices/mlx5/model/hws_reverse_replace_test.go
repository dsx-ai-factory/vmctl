// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/limits"
	"testing"
)

// Predicted from actual vendor binary; not a live-captured request.
func reverseReplacementPattern(uid uint16) []byte {
	in := hwsRequest(uid, hwsPattern, 0, 560)
	in[32] = 7
	copy(in[48:], []byte{0x10, 3, 0, 16})
	for i := 1; i <= 5; i++ {
		copy(in[48+i*8:], []byte{0x44, 7, 0, 2})
	}
	copy(in[96:], []byte{0x50, 7, 9, 0})
	return in
}
func reverseReplacementArgs() []byte {
	args := make([]byte, 64)
	for i, v := range []uint32{0x800, 0x45000000, 0x00004000, 0x00007aff, 0, 0} {
		binary.BigEndian.PutUint32(args[i*8+4:], v)
	}
	return args
}
func reverseReplacementExpected(t *testing.T, frame []byte, ip int) []byte {
	t.Helper()
	header, err := hex.DecodeString("450000000000400000007aff0000000000000000")
	if err != nil {
		t.Fatal(err)
	}
	out := bytes.Clone(frame[:ip])
	binary.BigEndian.PutUint16(out[ip-2:], 0x800)
	out = append(out, header...)
	return append(out, frame[ip+40:]...)
}
func reverseSavedInput(t *testing.T, tcp bool) ([]byte, [512]byte) {
	t.Helper()
	frame := reverseSaveFrame(t, tcp)
	p := flowPacket{frame: frame}
	match := packetMatch(frame)
	binary.BigEndian.PutUint32(match[236:], 0x12345678)
	if !p.applyPattern(chainReviewPattern(reverseSavePattern(t, 0), make([]byte, 128)), &match) {
		t.Fatal("save fixture")
	}
	return p.frame, match
}
func TestHWSPatternReverseReplacementProtocolQueued(t *testing.T) {
	for _, stage := range []string{"replace", "protocol"} {
		for _, reparse := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/%v", stage, reparse), func(t *testing.T) {
				m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
				pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
				frame, match := reverseSavedInput(t, false)
				pattern, args := reverseReplacementPattern(uid), reverseReplacementArgs()
				field := "ethertype"
				wanted := uint64(0x800)
				expected := reverseReplacementExpected(t, frame, 14)
				if stage == "protocol" {
					frame = expected
					expected = bytes.Clone(frame)
					expected[23] = 17
					binary.BigEndian.PutUint16(expected[24:], 0x7aee)
					pattern, args = protocolPattern(uid), make([]byte, 64)
					field, wanted = "ip_protocol", 17
				}
				before := bytes.Clone(frame)
				pat := mustCommand(t, m, 0xa00, pattern)
				arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 1))
				sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
				next := graphTable(t, m, uid, 2, false)
				grp := steeringRequest(uid, 1024)
				grp[16] = 4
				binary.BigEndian.PutUint32(grp[20:], next)
				grp[63] = 1
				mask := uint64(0xffff)
				if stage == "protocol" {
					mask = 0xff
				}
				set(grp[64:], "fte_match_set_lyr_2_4", field, mask)
				gid := mustCommand(t, m, 0x933, grp)
				entry := steeringRequest(uid, 840)
				entry[16] = 4
				binary.BigEndian.PutUint32(entry[20:], next)
				ctx := entry[64:]
				set(ctx, "flow_context", "group_id", uint64(gid))
				set(ctx, "flow_context", "action", 4)
				set(ctx, "flow_context", "destination_list_size", 1)
				set(section(ctx, "flow_context", "match_value"), "fte_match_set_lyr_2_4", field, wanted)
				binary.BigEndian.PutUint32(ctx[768:], 0xffff)
				mustCommand(t, m, 0x936, entry)
				st := stcModify(uid, sid, 5, 0x0e, 6, pat)
				binary.BigEndian.PutUint32(st[52:], arg)
				if reparse {
					st[32] = 2
				}
				mustCommand(t, m, 0xa01, st)
				mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x82, 3, next))
				w := argWQE(sq, arg+1, 0, 0)
				copy(w[64:], args)
				userPostGTA(t, m, mem, uar, sq, w)
				edit := gtaWQE(sq, rtc, 2, false, frame)
				binary.BigEndian.PutUint32(edit[20:], 3<<29)
				binary.BigEndian.PutUint32(edit[24:], 6)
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
				want := 0
				if reparse {
					want = 1
				}
				if len(link.tx) != want {
					t.Fatalf("packets%d want%d", len(link.tx), want)
				}
				if reparse && (!bytes.Equal(link.tx[0], expected) || patternReviewChecksum(link.tx[0][14:34]) != 0) || !bytes.Equal(frame, before) {
					t.Fatal("replacement/protocol bytes or header checksum")
				}
				userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, true, frame))
				forward()
				if len(link.tx) != want {
					t.Fatal("deleted reverse stage active")
				}
			})
		}
	}
}
func TestHWSPatternReverseReplacementProtocolBoundaries(t *testing.T) {
	for _, tcp := range []bool{false, true} {
		for _, tag := range []uint16{0, 0x8100, 0x88a8} {
			frame, match := reverseSavedInput(t, tcp)
			ip := 14
			if tag != 0 {
				wrapped := append(bytes.Clone(frame[:12]), byte(tag>>8), byte(tag), 0x12, 0x34)
				frame = append(wrapped, frame[12:]...)
				ip = 18
			}
			frame = append(frame, 0xab, 0xcd, 0xef)
			before := bytes.Clone(frame)
			p := flowPacket{frame: frame}
			prior := match
			if !p.applyPattern(chainReviewPattern(reverseReplacementPattern(0), reverseReplacementArgs()), &match) || !bytes.Equal(p.frame, reverseReplacementExpected(t, frame, ip)) || match != prior || !bytes.Equal(frame, before) {
				t.Fatal("reverse replacement atomic/anchors")
			}
			inherited := bytes.Clone(p.frame[ip+20:])
			if !p.refresh(&match) {
				t.Fatal("reparse")
			}
			before = bytes.Clone(p.frame)
			if !p.applyPattern(chainReviewPattern(protocolPattern(0), make([]byte, 64)), &match) || !bytes.Equal(p.frame[ip+20:], inherited) || patternReviewChecksum(p.frame[ip:ip+20]) != 0 {
				t.Fatal("protocol checksum boundary")
			}
			if p.frame[ip+9] != byte(binary.BigEndian.Uint32(match[220:])>>16) || get(match[:], "fte_match_set_lyr_2_4", "ip_protocol") != 0 {
				t.Fatal("protocol parser must await reparse")
			}
			if !p.refresh(&match) || get(match[:], "fte_match_set_lyr_2_4", "ip_protocol") != uint64(p.frame[ip+9]) {
				t.Fatal("protocol reparse")
			}
		}
	}
	frame, match := reverseSavedInput(t, false)
	frame = append(frame, make([]byte, limits.MaxFrame-len(frame))...)
	p := flowPacket{frame: frame}
	if !p.applyPattern(chainReviewPattern(reverseReplacementPattern(0), reverseReplacementArgs()), &match) || len(p.frame) != limits.MaxFrame-20 {
		t.Fatal("bounded shrink rejected")
	}
}
func TestHWSPatternReverseReplacementOperandAndRejection(t *testing.T) {
	frame, match := reverseSavedInput(t, false)
	args := reverseReplacementArgs()
	binary.BigEndian.PutUint32(args[20:], 0x12344000)
	binary.BigEndian.PutUint32(args[28:], 0x11223344)
	p := flowPacket{frame: frame}
	if !p.applyPattern(chainReviewPattern(reverseReplacementPattern(0), args), &match) || binary.BigEndian.Uint32(p.frame[18:22]) != 0x12344000 || binary.BigEndian.Uint32(p.frame[22:26]) != 0x11223344 {
		t.Fatal("replacement ignored inline ARG words")
	}
	before := bytes.Clone(p.frame)
	if p.applyPattern(chainReviewPattern(protocolPattern(0), make([]byte, 64)), &match) || !bytes.Equal(p.frame, before) {
		t.Fatal("unsupported protocol seed mutated")
	}
	for _, at := range []int{14, 18, 19, 20, 58, 60} {
		frame, match := reverseSavedInput(t, false)
		if at == 18 || at == 19 {
			clear(frame[18:20])
		} else if at == 60 {
			clear(frame[60:62])
		} else {
			frame[at] ^= 0x80
		}
		before := bytes.Clone(frame)
		p := flowPacket{frame: frame}
		if p.applyPattern(chainReviewPattern(reverseReplacementPattern(0), reverseReplacementArgs()), &match) || !bytes.Equal(p.frame, before) {
			t.Fatal("invalid reverse input accepted")
		}
	}
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for _, at := range []int{56, 57, 58, 59, 60, 96, 97, 98, 99, 100} {
		bad := reverseReplacementPattern(uid)
		bad[at] ^= 1
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
}

func TestHWSPatternReverseReplacementTruncation(t *testing.T) {
	frame, match := reverseSavedInput(t, false)
	for _, n := range []int{0, 13, 53, 60, len(frame) - 1} {
		p := flowPacket{frame: frame[:n]}
		prior := match
		if p.applyPattern(chainReviewPattern(reverseReplacementPattern(0), reverseReplacementArgs()), &match) || match != prior {
			t.Fatal("truncated reverse replacement accepted")
		}
	}
	p := flowPacket{frame: frame}
	if p.applyPattern(chainReviewPattern(reverseReplacementPattern(0), make([]byte, 55)), &match) {
		t.Fatal("short ARG range accepted")
	}
	seed := reverseReplacementExpected(t, frame, 14)
	for _, n := range []int{0, 13, 33, 40, len(seed) - 1} {
		p := flowPacket{frame: seed[:n]}
		prior := match
		if p.applyPattern(chainReviewPattern(protocolPattern(0), make([]byte, 64)), &match) || match != prior {
			t.Fatal("truncated reverse protocol accepted")
		}
	}
	for _, at := range []int{14, 15, 16, 18, 20, 21, 22, 23, 24, 26, 33} {
		bad := bytes.Clone(seed)
		bad[at] ^= 1
		before := bytes.Clone(bad)
		p := flowPacket{frame: bad}
		if p.applyPattern(chainReviewPattern(protocolPattern(0), make([]byte, 64)), &match) || !bytes.Equal(p.frame, before) {
			t.Fatal("altered seed accepted")
		}
	}
}
