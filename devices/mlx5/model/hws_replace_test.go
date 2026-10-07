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

func replacementPattern(uid uint16) []byte {
	in := hwsRequest(uid, hwsPattern, 0, 560)
	in[32] = 12
	copy(in[48:], []byte{0x10, 3, 0, 16})
	for i := 1; i <= 10; i++ {
		copy(in[48+i*8:], []byte{0x44, 7, 0, 2})
	}
	copy(in[48+11*8:], []byte{0x50, 7, 9, 0})
	return in
}
func replacementArgs() []byte {
	args := make([]byte, 128)
	for i, v := range []uint32{0x86dd, 0x60000000, 0x00000100, 0x0064ff9b, 0, 0, 0, 0x0064ff9b, 0, 0, 0} {
		binary.BigEndian.PutUint32(args[i*8+4:], v)
	}
	return args
}
func replacementExpected(frame, args []byte, ip int) []byte {
	result := bytes.Clone(frame[:ip])
	binary.BigEndian.PutUint16(result[ip-2:], 0x86dd)
	for i := 1; i <= 10; i++ {
		result = append(result, args[i*8+4:i*8+8]...)
	}
	return append(result, frame[ip+20:]...)
}
func TestHWSPatternReplacementQueuedReparse(t *testing.T) {
	for _, reparse := range []bool{false, true} {
		t.Run(fmt.Sprint(reparse), func(t *testing.T) {
			m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
			pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
			pat := mustCommand(t, m, 0xa00, replacementPattern(uid))
			arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 1))
			leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
			sid := binary.BigEndian.Uint32(leaf.context[32:])
			next := graphTable(t, m, uid, 2, true)
			def := hwsRequest(uid, hwsDefiner, 0, 144)
			def[35] = 61
			def[51], def[50], def[49] = 1, 148, 144
			binary.BigEndian.PutUint32(def[132:], 0xffff)
			binary.BigEndian.PutUint32(def[128:], 0xffffffff)
			binary.BigEndian.PutUint32(def[124:], 0xffffffff)
			did := mustCommand(t, m, 0xa00, def)
			ri := hwsRequest(uid, hwsRTC, 0, 144)
			copy(ri[16:], leaf.context[:])
			binary.BigEndian.PutUint32(ri[44:], did)
			nr := mustCommand(t, m, 0xa00, ri)
			mustCommand(t, m, 0x93c, rtcBind(uid, next, 0, nr))
			st := stcModify(uid, sid, 5, 0x0e, 6, pat)
			binary.BigEndian.PutUint32(st[52:], arg)
			if reparse {
				st[32] = 2
			}
			mustCommand(t, m, 0xa01, st)
			mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x82, 3, next))
			args := replacementArgs()
			for i := 0; i < 2; i++ {
				w := argWQE(sq, arg+uint32(i), uint16(i*2), 0)
				copy(w[64:], args[i*64:(i+1)*64])
				userPostGTA(t, m, mem, uar, sq, w)
			}
			frame := patternUDP(t)
			before := bytes.Clone(frame)
			down := gtaWQE(sq, nr, 4, false, frame)
			clear(down[96:])
			binary.BigEndian.PutUint16(down[118:], 0x86dd)
			binary.BigEndian.PutUint32(down[112:], 0x12345678)
			binary.BigEndian.PutUint32(down[108:], 0xea11003c)
			userPostGTA(t, m, mem, uar, sq, down)
			edit := gtaWQE(sq, rtc, 6, false, frame)
			binary.BigEndian.PutUint32(edit[20:], 3<<29)
			binary.BigEndian.PutUint32(edit[24:], 6)
			binary.BigEndian.PutUint32(edit[32:], 5)
			clear(edit[36:40])
			userPostGTA(t, m, mem, uar, sq, edit)
			mustCommand(t, m, 0x936, entryJump(0, root, group, target))
			var metadata [32]byte
			binary.BigEndian.PutUint32(metadata[28:], 0x12345678)
			binary.BigEndian.PutUint32(metadata[12:], 0xea11003c)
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
				t.Fatalf("reparse=%v transmitted=%d", reparse, len(link.tx))
			}
			if reparse && !bytes.Equal(link.tx[0], replacementExpected(frame, args, 14)) {
				t.Fatalf("replacement bytes %x", link.tx[0])
			}
			if !bytes.Equal(frame, before) {
				t.Fatal("caller changed")
			}
			binary.BigEndian.PutUint32(mem.data[0x30000:], m.cqs[1].producer)
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 8, true, frame))
			forward()
			if len(link.tx) != want {
				t.Fatal("deleted replacement survived")
			}
		})
	}
}
func TestHWSPatternReplacementAtomicBounds(t *testing.T) {
	in := replacementPattern(0)
	ops := make([][8]byte, 12)
	for i := range ops {
		copy(ops[i][:], in[48+i*8:])
	}
	args := replacementArgs()
	edit := &patternEdit{pattern: &hwsLeaf{pattern: ops}, argument: &hwsLeaf{argData: args}}
	for _, size := range []int{limits.MaxFrame - 20, limits.MaxFrame - 19} {
		frame := patternUDP(t)
		frame = append(frame, make([]byte, size-len(frame))...)
		before := bytes.Clone(frame)
		p := flowPacket{frame: frame}
		var match [512]byte
		match[220] = 0x55
		ok := p.applyPattern(edit, &match)
		if ok != (size == limits.MaxFrame-20) {
			t.Fatal("final frame limit")
		}
		if ok && len(p.frame) != limits.MaxFrame {
			t.Fatal("final length")
		}
		if !ok && !bytes.Equal(p.frame, before) || !bytes.Equal(frame, before) || match[220] != 0x55 {
			t.Fatal("atomic bounds")
		}
	}
	// One VLAN preserves its tag and uses the original IP/L4 anchors.
	frame := patternUDP(t)
	tagged := append(bytes.Clone(frame[:12]), 0x81, 0, 0x12, 0x34)
	tagged = append(tagged, frame[12:]...)
	p := flowPacket{frame: tagged}
	var match [512]byte
	if !p.applyPattern(edit, &match) || !bytes.Equal(p.frame, replacementExpected(tagged, args, 18)) {
		t.Fatal("VLAN anchors")
	}
	for _, at := range []int{14, 20, 23, 38} {
		frame := patternUDP(t)
		frame[at] = 0xff
		before := bytes.Clone(frame)
		p := flowPacket{frame: frame}
		if p.applyPattern(edit, &match) || !bytes.Equal(p.frame, before) {
			t.Fatal("unsupported packet mutated")
		}
	}
}
func TestHWSPatternReplacementRejectsUnsupportedForms(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for _, at := range []int{56, 57, 58, 59, 60, 136, 137, 138, 139, 140} {
		bad := replacementPattern(uid)
		bad[at] ^= 1
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	bad := replacementPattern(uid)
	bad[32] = 11
	clear(bad[48+11*8:])
	ownerStatus(t, m, 0xa00, bad, 16, 3)
}

func TestHWSPatternRejectsStandaloneEtherType(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for _, n := range []byte{1, 2} {
		in := hwsRequest(uid, hwsPattern, 0, 560)
		in[32] = n
		copy(in[48:], []byte{0x10, 3, 0, 16})
		if n == 2 {
			in[56] = 0x60
		}
		ownerStatus(t, m, 0xa00, in, 16, 3)
	}
}

func TestHWSPatternReplacementTCPAndLiteralWordOrder(t *testing.T) {
	in := replacementPattern(0)
	ops := make([][8]byte, 12)
	for i := range ops {
		copy(ops[i][:], in[48+i*8:])
	}
	args := replacementArgs()
	for i, v := range []uint32{0x60000000, 0x00000100, 0x11223344, 0x55667788, 0x99aabbcc, 0xddeeff00, 0x01020304, 0x05060708, 0x090a0b0c, 0x0d0e0f10} {
		binary.BigEndian.PutUint32(args[(i+1)*8+4:], v)
	}
	header, err := hex.DecodeString("6000000000000100112233445566778899aabbccddeeff000102030405060708090a0b0c0d0e0f10")
	if err != nil {
		t.Fatal(err)
	}
	frame := patternUDP(t)
	frame[23] = 6
	frame[46] = 0x50
	binary.BigEndian.PutUint16(frame[50:], 0x3456)
	tagged := append(bytes.Clone(frame[:12]), 0x88, 0xa8, 0x43, 0x21)
	tagged = append(tagged, frame[12:]...)
	expected := bytes.Clone(tagged[:18])
	binary.BigEndian.PutUint16(expected[16:], 0x86dd)
	expected = append(expected, header...)
	expected = append(expected, tagged[38:]...)
	p := flowPacket{frame: tagged}
	var match [512]byte
	if !p.applyPattern(&patternEdit{pattern: &hwsLeaf{pattern: ops}, argument: &hwsLeaf{argData: args}}, &match) || !bytes.Equal(p.frame, expected) {
		t.Fatalf("TCP replacement/word order: %x", p.frame)
	}
}
