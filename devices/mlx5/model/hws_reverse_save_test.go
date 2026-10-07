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

// Binary-derived prediction, not a captured live request (reverse-nat64-plan.txt).
func reverseSavePattern(t *testing.T, uid uint16) []byte {
	t.Helper()
	raw, err := hex.DecodeString("30100000005600003014000000530000311e0010005500006000000000000000304a0008005510006000000000000000311c000800551800100d000000000000100e000000000000100f00000000000010100000000000001011000000000000101200000000000010130000000000001014000000000000")
	if err != nil {
		t.Fatal(err)
	}
	in := hwsRequest(uid, hwsPattern, 0, 560)
	in[32] = 15
	copy(in[48:], raw)
	return in
}
func reverseSaveFrame(t *testing.T, tcp bool) []byte {
	t.Helper()
	original := patternUDP(t)
	if tcp {
		original[23] = 6
		original[46] = 0x50
	}
	frame := copyBackExpected(t, original)
	copy(frame[14:18], []byte{0x6a, 0xb5, 0x12, 0x34}) // TC ab, nonzero flow label.
	for i, v := range []uint32{0x20010db8, 0xdeadbeef, 0x01020304, 0xc0000201, 0x20010db9, 0x12345678, 0x9abcdef0, 0xc6336402} {
		binary.BigEndian.PutUint32(frame[22+i*4:], v)
	}
	reverseSaveRepair(frame)
	return frame
}
func reverseSaveRepair(frame []byte) {
	at := 60
	if frame[20] == 6 {
		at = 70
	}
	clear(frame[at : at+2])
	check := copyBackTransportChecksum(frame)
	if frame[20] == 17 && check == 0 {
		check = 0xffff
	}
	binary.BigEndian.PutUint16(frame[at:at+2], check)
}
func reverseSaveExpected(frame, args []byte) []byte {
	expected := bytes.Clone(frame)
	for i := 0; i < 8; i++ {
		copy(expected[22+i*4:26+i*4], args[(i+7)*8+4:(i+7)*8+8])
	}
	reverseSaveRepair(expected)
	return expected
}
func TestHWSPatternReverseSaveQueued(t *testing.T) {
	for _, tcp := range []bool{false, true} {
		t.Run(fmt.Sprint(tcp), func(t *testing.T) {
			m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
			pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
			pat := mustCommand(t, m, 0xa00, reverseSavePattern(t, uid))
			arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 2))
			sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
			st := stcModify(uid, sid, 5, 0x0e, 6, pat)
			binary.BigEndian.PutUint32(st[52:], arg)
			mustCommand(t, m, 0xa01, st)
			frame := reverseSaveFrame(t, tcp)
			before := bytes.Clone(frame)
			args := make([]byte, 128)
			for i := 0; i < 2; i++ {
				w := argWQE(sq, arg+2+uint32(i), uint16(i*2), 0)
				copy(w[64:], args[i*64:(i+1)*64])
				userPostGTA(t, m, mem, uar, sq, w)
			}
			edit := gtaWQE(sq, rtc, 4, false, frame)
			binary.BigEndian.PutUint32(edit[20:], 3<<29)
			binary.BigEndian.PutUint32(edit[32:], 5)
			clear(edit[36:40])
			binary.BigEndian.PutUint32(edit[92:], 2)
			userPostGTA(t, m, mem, uar, sq, edit)
			mustCommand(t, m, 0x936, entryJump(0, root, group, target))
			forward := func() {
				t.Helper()
				if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
					t.Fatal(err)
				}
			}
			forward()
			if len(link.tx) != 1 || !bytes.Equal(link.tx[0], reverseSaveExpected(frame, args)) || !bytes.Equal(frame, before) || copyBackTransportChecksum(link.tx[0]) != 0 {
				t.Fatal("reverse queued save/checksum")
			}
			// Every one of the eight address words comes from its own ARG low32 slot.
			for i := 0; i < 8; i++ {
				binary.BigEndian.PutUint32(args[(i+7)*8+4:], uint32(i+1)*0x01020304)
			}
			binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
			for i := 0; i < 2; i++ {
				w := argWQE(sq, arg+2+uint32(i), uint16(6+i*2), 0)
				copy(w[64:], args[i*64:(i+1)*64])
				userPostGTA(t, m, mem, uar, sq, w)
			}
			forward()
			if len(link.tx) != 2 || !bytes.Equal(link.tx[1], reverseSaveExpected(frame, args)) || copyBackTransportChecksum(link.tx[1]) != 0 {
				t.Fatal("reverse ARG address values")
			}
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 10, true, frame))
			forward()
			if len(link.tx) != 2 {
				t.Fatal("deleted reverse save active")
			}
		})
	}
}
func TestHWSPatternReverseSaveMetadataAndErrors(t *testing.T) {
	edit := chainReviewPattern(reverseSavePattern(t, 0), make([]byte, 128))
	for _, tcp := range []bool{false, true} {
		frame := reverseSaveFrame(t, tcp)
		if copyBackTransportChecksum(frame) != 0 {
			t.Fatal("invalid fixture")
		}
		match := packetMatch(frame)
		binary.BigEndian.PutUint32(match[236:], 0x12345678)
		p := flowPacket{frame: frame}
		if !p.applyPattern(edit, &match) || binary.BigEndian.Uint32(match[216:]) != 0xc0000201 || binary.BigEndian.Uint32(match[228:]) != 0xc6336402 || binary.BigEndian.Uint32(match[220:]) != 0xab000028|uint32(frame[20])<<16 || binary.BigEndian.Uint32(match[236:]) != 0x12345678 || !allZero(match[32:64]) {
			t.Fatal("reverse metadata/parser")
		}
		if !bytes.Equal(p.frame, reverseSaveExpected(frame, make([]byte, 128))) || !bytes.Equal(p.frame[14:22], frame[14:22]) {
			t.Fatal("reverse altered header fields")
		}
		at := 60
		if tcp {
			at = 70
		}
		frame[at] ^= 1
		residual := copyBackTransportChecksum(frame)
		p = flowPacket{frame: frame}
		match = packetMatch(frame)
		if !p.applyPattern(edit, &match) || copyBackTransportChecksum(p.frame) != residual || residual == 0 {
			t.Fatal("bad checksum not preserved")
		}
	}
}
func TestHWSPatternReverseSaveAtomicBounds(t *testing.T) {
	edit := chainReviewPattern(reverseSavePattern(t, 0), make([]byte, 128))
	for _, at := range []int{14, 18, 19, 20, 58, 60} {
		frame := reverseSaveFrame(t, false)
		switch at {
		case 18, 19:
			clear(frame[18:20])
		case 20:
			frame[20] = 44
		case 60:
			clear(frame[60:62])
		default:
			frame[at] ^= 0x80
		}
		before := bytes.Clone(frame)
		match := packetMatch(frame)
		prior := match
		p := flowPacket{frame: frame}
		if p.applyPattern(edit, &match) || !bytes.Equal(p.frame, before) || match != prior {
			t.Fatalf("invalid packet %d mutated", at)
		}
	}
	frame := reverseSaveFrame(t, false)
	for _, n := range []int{0, 13, 53, 60, len(frame) - 1} {
		p := flowPacket{frame: frame[:n]}
		var match [512]byte
		if p.applyPattern(edit, &match) {
			t.Fatal("truncated reverse frame accepted")
		}
	}
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for i := 0; i < 15; i++ {
		bad := reverseSavePattern(t, uid)
		bad[48+i*8] ^= 1
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	bad := reverseSavePattern(t, uid)
	bad[32] = 14
	clear(bad[160:])
	ownerStatus(t, m, 0xa00, bad, 16, 3)
}

func TestHWSPatternReverseSaveVLANPaddingAndUDPZeroResult(t *testing.T) {
	edit := chainReviewPattern(reverseSavePattern(t, 0), make([]byte, 128))
	plain := reverseSaveFrame(t, false)
	for _, tag := range []uint16{0x8100, 0x88a8} {
		wrap := func(frame []byte) []byte {
			out := append(bytes.Clone(frame[:12]), byte(tag>>8), byte(tag), 0x12, 0x34)
			out = append(out, frame[12:]...)
			return append(out, 0xab, 0xcd, 0xef)
		}
		frame := wrap(plain)
		expected := wrap(reverseSaveExpected(plain, make([]byte, 128)))
		p := flowPacket{frame: frame}
		match := packetMatch(frame)
		if !p.applyPattern(edit, &match) || !bytes.Equal(p.frame, expected) {
			t.Fatal("reverse VLAN/padding")
		}
	}
	// For old→zero addresses, input HC is the complement of their folded sum.
	// This creates a zero result without using the incremental helper as oracle.
	frame := bytes.Clone(plain)
	check := patternReviewChecksum(frame[22:54])
	if check == 0 {
		t.Fatal("nonzero-checksum fixture")
	}
	binary.BigEndian.PutUint16(frame[60:], check)
	p := flowPacket{frame: frame}
	match := packetMatch(frame)
	if !p.applyPattern(edit, &match) || binary.BigEndian.Uint16(p.frame[60:62]) != 0xffff {
		t.Fatal("reverse zero UDP result not canonicalized")
	}
}
