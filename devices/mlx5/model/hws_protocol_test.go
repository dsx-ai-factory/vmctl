// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"fmt"
	"testing"
)

func protocolPattern(uid uint16) []byte {
	in := hwsRequest(uid, hwsPattern, 0, 560)
	in[32] = 2
	copy(in[48:], []byte{0x30, 0x55, 0x10, 8, 0, 0x4a, 0, 0, 0x60})
	return in
}
func protocolSkeleton(t *testing.T) []byte {
	t.Helper()
	frame := patternUDP(t)
	return replacementExpected(frame, replacementArgs(), 14)
}
func TestHWSPatternProtocolQueuedReparse(t *testing.T) {
	for _, reparse := range []bool{false, true} {
		t.Run(fmt.Sprint(reparse), func(t *testing.T) {
			m, mem, link, uid, uar, sq, rtc, target, root, group := userEntryFixture(t)
			pd := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "pd")
			pat := mustCommand(t, m, 0xa00, protocolPattern(uid))
			arg := mustCommand(t, m, 0xa00, argRequest(uid, pd, 0))
			sid := binary.BigEndian.Uint32(m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[32:])
			next := graphTable(t, m, uid, 2, false)
			grp := steeringRequest(uid, 1024)
			grp[16] = 4
			binary.BigEndian.PutUint32(grp[20:], next)
			grp[63] = 1
			set(grp[64:], "fte_match_set_lyr_2_4", "ip_protocol", 0xff)
			gid := mustCommand(t, m, 0x933, grp)
			entry := steeringRequest(uid, 840)
			entry[16] = 4
			binary.BigEndian.PutUint32(entry[20:], next)
			ctx := entry[64:]
			set(ctx, "flow_context", "group_id", uint64(gid))
			set(ctx, "flow_context", "action", 4)
			set(ctx, "flow_context", "destination_list_size", 1)
			set(section(ctx, "flow_context", "match_value"), "fte_match_set_lyr_2_4", "ip_protocol", 17)
			binary.BigEndian.PutUint32(ctx[768:], 0xffff)
			mustCommand(t, m, 0x936, entry)
			st := stcModify(uid, sid, 5, 0x0e, 6, pat)
			binary.BigEndian.PutUint32(st[52:], arg)
			if reparse {
				st[32] = 2
			}
			mustCommand(t, m, 0xa01, st)
			mustCommand(t, m, 0xa01, stcModify(uid, sid, 6, 0x82, 3, next))
			frame := protocolSkeleton(t)
			original := bytes.Clone(frame)
			edit := gtaWQE(sq, rtc, 0, false, frame)
			binary.BigEndian.PutUint32(edit[20:], 3<<29)
			binary.BigEndian.PutUint32(edit[24:], 6)
			binary.BigEndian.PutUint32(edit[32:], 5)
			clear(edit[36:40])
			userPostGTA(t, m, mem, uar, sq, edit)
			mustCommand(t, m, 0x936, entryJump(0, root, group, target))
			var metadata [32]byte
			binary.BigEndian.PutUint32(metadata[12:], 0xea11003c)
			binary.BigEndian.PutUint32(metadata[28:], 0x12345678)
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
				t.Fatalf("reparse%v packets%d", reparse, len(link.tx))
			}
			expected := bytes.Clone(frame)
			expected[20] = 17
			if reparse && !bytes.Equal(link.tx[0], expected) || !bytes.Equal(frame, original) {
				t.Fatal("protocol copy changed extra bytes")
			}
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, true, frame))
			forward()
			if len(link.tx) != want {
				t.Fatal("deleted protocol copy active")
			}
		})
	}
}
func TestHWSPatternProtocolTransitionalBounds(t *testing.T) {
	in := protocolPattern(0)
	ops := make([][8]byte, 2)
	copy(ops[0][:], in[48:])
	copy(ops[1][:], in[56:])
	edit := &patternEdit{pattern: &hwsLeaf{pattern: ops}, argument: &hwsLeaf{argData: bytes.Repeat([]byte{0xff}, 64)}}
	for _, tcp := range []bool{false, true} {
		frame := protocolSkeleton(t)
		var match [512]byte
		binary.BigEndian.PutUint32(match[220:], 0xea11003c)
		if tcp {
			frame[66] = 0x50
			binary.BigEndian.PutUint32(match[220:], 0xea06003c)
		}
		before := bytes.Clone(frame)
		p := flowPacket{frame: frame}
		originalMatch := match
		if !p.applyPattern(edit, &match) || match != originalMatch {
			t.Fatal("protocol copy altered metadata/parser before reparse")
		}
		before[20] = byte(binary.BigEndian.Uint32(match[220:]) >> 16)
		if !bytes.Equal(p.frame, before) {
			t.Fatal("protocol copy altered inherited checksum/payload")
		}
	}
	for _, at := range []int{14, 18, 20, 21, 22, 26, 38, 42, 58} {
		frame := protocolSkeleton(t)
		frame[at] ^= 1
		before := bytes.Clone(frame)
		p := flowPacket{frame: frame}
		var match [512]byte
		binary.BigEndian.PutUint32(match[220:], 0xea11003c)
		prior := match
		if p.applyPattern(edit, &match) || match != prior || !bytes.Equal(p.frame, before) {
			t.Fatalf("unsupported packet at%d mutated", at)
		}
	}
	frame := protocolSkeleton(t)
	for _, n := range []int{0, 13, 40, 60, len(frame) - 1} {
		p := flowPacket{frame: frame[:n]}
		var match [512]byte
		binary.BigEndian.PutUint32(match[220:], 0xea11003c)
		if p.applyPattern(edit, &match) {
			t.Fatal("truncated frame accepted")
		}
	}
}
func TestHWSPatternProtocolRejectsOtherCopyForms(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for _, at := range []int{48, 49, 50, 51, 52, 53, 54, 55, 56} {
		bad := protocolPattern(uid)
		bad[at] ^= 1
		ownerStatus(t, m, 0xa00, bad, 16, 3)
	}
	bad := protocolPattern(uid)
	bad[32] = 1
	clear(bad[56:])
	ownerStatus(t, m, 0xa00, bad, 16, 3)
}
