// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

func TestHWSC3QueuedNICReceive(t *testing.T) {
	for _, reg := range []struct {
		field    uint16
		selector byte
		at       int
	}{{0x54, 147, 224}, {0x57, 142, 212}, {0x58, 143, 208}} {
		for _, value := range []uint32{0, 0x81234567} {
			m, mem, link, uid, uar, sq, rtc, stc, target, root, group := ownedNICGraph(t)
			def := hwsRequest(uid, hwsDefiner, 0, 144)
			def[35] = 61
			// Match C3 and unchanged C0 after editing. HL selectors are primary OFED DW indices.
			def[51], def[50] = reg.selector, 148
			binary.BigEndian.PutUint32(def[132:], 0xffffffff)
			binary.BigEndian.PutUint32(def[128:], 0xffffffff)
			did := mustCommand(t, m, 0xa00, def)
			create := hwsRequest(uid, hwsRTC, 0, 144)
			copy(create[16:], m.hwsLeaves[resourceKey{hwsRTC, rtc}].context[:])
			binary.BigEndian.PutUint32(create[44:], did)
			binary.BigEndian.PutUint32(create[56:], 4)
			nextRTC := mustCommand(t, m, 0xa00, create)
			table := steeringRequest(uid, 64)
			table[25], table[26] = 2, 0x80
			next := mustCommand(t, m, 0x930, table)
			bind := rtcBind(uid, next, nextRTC, 0)
			bind[16] = 0
			mustCommand(t, m, 0x93c, bind)
			st := stcModify(uid, stc, 5, 6, 6, 0)
			binary.BigEndian.PutUint16(st[48:], 0x1000|reg.field)
			mustCommand(t, m, 0xa01, st)
			mustCommand(t, m, 0xa01, stcModify(uid, stc, 6, 0x82, 3, next))
			frame := ethernetFrame()
			original := bytes.Clone(frame)
			down := gtaWQE(sq, nextRTC, 0, false, frame)
			clear(down[96:])
			binary.BigEndian.PutUint32(down[116:], value)
			userPostGTA(t, m, mem, uar, sq, down)
			edit := gtaWQE(sq, rtc, 2, false, frame)
			binary.BigEndian.PutUint32(edit[20:], 3<<29)
			binary.BigEndian.PutUint32(edit[24:], 6)
			binary.BigEndian.PutUint32(edit[32:], 5)
			clear(edit[36:40])
			binary.BigEndian.PutUint32(edit[92:], value)
			userPostGTA(t, m, mem, uar, sq, edit)
			mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
			before := m.cqs[1].producer
			link.rx = append(link.rx, frame)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if m.cqs[1].producer != before+1 || !bytes.Equal(mem.data[0x60ffa:0x61000], original[:6]) || !bytes.Equal(mem.data[0x64000:0x64036], original[6:]) {
				t.Fatal("metadata match did not deliver unchanged frame to owned RQ")
			}
			// Post another RQ descriptor, then replace the edit with a nonmatching value.
			// No completion proves metadata matching, rather than a catch-all receive path.
			copy(mem.data[0x52010:0x52020], mem.data[0x52000:0x52010])
			binary.BigEndian.PutUint32(mem.data[0x32000:], 2)
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 4, true, frame))
			binary.BigEndian.PutUint16(edit[1:3], 6)
			binary.BigEndian.PutUint32(edit[92:], 0x87654321)
			userPostGTA(t, m, mem, uar, sq, edit)
			before = m.cqs[1].producer
			link.rx = append(link.rx, frame)
			if err := m.HandleEvents(); err != nil {
				t.Fatal(err)
			}
			if m.cqs[1].producer != before {
				t.Fatal("nonmatching metadata bypassed downstream rule")
			}
			if len(link.tx) != 0 || !bytes.Equal(frame, original) {
				t.Fatal("metadata edit changed frame or transmitted it")
			}
		}
	}
}

func TestHWSC3CapabilityContract(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for _, owner := range []uint16{0, uid} {
		for _, mode := range []uint16{0, 1} {
			for _, group := range []uint16{7, 8} {
				in := steeringRequest(owner, 16)
				binary.BigEndian.PutUint16(in[6:], group*2|mode)
				out := ownerStatus(t, m, 0x100, in, 4112, 0)
				offsets := []int{16 + 0x10f}
				if group == 7 {
					offsets = []int{16 + 0x20f, 16 + 0x38f}
				}
				for _, at := range offsets {
					if out[at]&0xfc != 0xfc {
						t.Fatalf("group%d availability%02x", group, out[at])
					}
				}
				if group == 7 {
					for _, sectionName := range []string{"ft_field_support", "ft_field_bitmask_support"} {
						fields := section(out[16+256:16+320], "flow_table_prop_layout", sectionName)
						for _, name := range []string{"metadata_reg_c_3", "metadata_reg_c_6", "metadata_reg_c_7"} {
							if get(fields, "flow_table_fields_supported", name) != 1 {
								t.Fatalf("NIC_TX %s missing", name)
							}
						}
					}
				}
			}
		}
	}
	m.switchID = 0
	for _, mode := range []uint16{0, 1} {
		for _, group := range []uint16{7, 8} {
			in := make([]byte, 16)
			binary.BigEndian.PutUint16(in[6:], group*2|mode)
			out := firmware(t, m, 0x100, in, 4112)
			offsets := []int{16 + 0x10f}
			if group == 7 {
				offsets = []int{16 + 0x20f, 16 + 0x38f}
			}
			for _, at := range offsets {
				if out[0] == 0 && out[at]&0xc8 != 0 {
					t.Fatal("nonmanager acquired C3 availability")
				}
			}
		}
	}
}
func TestHWSC3FirmwareCopyAndPreservation(t *testing.T) {
	m, _ := sfManager(t)
	link := &testLink{}
	m.SetPacketLink(link)
	// A partial literal SET followed by full COPY out of C3 uses the firmware
	// path, independent of the HWS runtime-DW7 SET contract.
	in := metadataAlloc(4, 12, 0xabc)
	in[17] = 0x54
	in[15] = 2
	in = append(in, []byte{0x30, 0x54, 0, 0, 0, 0x56, 0, 0}...)
	header := mustCommand(t, m, 0x940, in)
	root, rg := ownedTable(t, m, 0, 4, 0)
	gtaRoot(t, m, root)
	next := graphTable(t, m, 0, 1, false)
	group := steeringRequest(0, 1024)
	group[16], group[63] = 4, 8
	binary.BigEndian.PutUint32(group[20:], next)
	for _, at := range []int{224, 216} {
		binary.BigEndian.PutUint32(group[64+at:], 0xffffffff)
	}
	ng := mustCommand(t, m, 0x933, group)
	rule := entryJump(0, next, ng, 0)
	binary.BigEndian.PutUint32(rule[832:], 0xffff)
	values := section(rule[64:], "flow_context", "match_value")
	for _, at := range []int{224, 216} {
		binary.BigEndian.PutUint32(values[at:], 0x3344abc8)
	}
	mustCommand(t, m, 0x936, rule)
	jump := entryJump(0, root, rg, next)
	set(jump[64:], "flow_context", "action", 0x44)
	set(jump[64:], "flow_context", "modify_header_id", uint64(header))
	mustCommand(t, m, 0x936, jump)
	ownerStatus(t, m, 0x941, resourceIn(0, header), 16, 6)
	var metadata [32]byte
	for i := 0; i < 8; i++ {
		binary.BigEndian.PutUint32(metadata[4*i:], uint32(0x11111111*i))
	}
	binary.BigEndian.PutUint32(metadata[16:], 0x33445678)
	packet := switchPacket{frame: ethernetFrame(), metadata: &metadata, registerB: 0xdeadbeef, flowTag: 0xabcdef}
	if _, err := m.forwardSwitch(packet); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("firmware C3 edit/copy did not forward")
	}
	input := switchMatch(packet)
	hit, after, evaluation, lookupErr := m.evaluateFlowTagged(root, input, packet.frame, time.Now(), packet.registerB, packet.flowTag)
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	expected := input
	binary.BigEndian.PutUint32(expected[224:], 0x3344abc8)
	binary.BigEndian.PutUint32(expected[216:], 0x3344abc8)
	if hit == nil || after != expected || evaluation.registerB != packet.registerB || evaluation.flowTag != packet.flowTag || !bytes.Equal(evaluation.frame, packet.frame) {
		t.Fatal("C3 firmware changed unrelated state")
	}
	for _, kind := range []byte{0, 1, 4} {
		req := bytes.Clone(in)
		req[12] = kind
		uid := steeringUID(t, m)
		binary.BigEndian.PutUint16(req[2:], uid)
		id := mustCommand(t, m, 0x940, req)
		other := steeringUID(t, m)
		ownerStatus(t, m, 0x941, resourceIn(other, id), 16, 3)
		mustCommand(t, m, 0x941, resourceIn(uid, id))
	}
	// No widening of C8+, hash destinations, or ARG/pattern operations.
	for _, a := range [][8]byte{{0x10, 0x8f}, {0x10, 0x90}, {0x30, 0x81, 0, 0, 0, 0x54, 0, 0}} {
		if _, ok := parseHWSMetadataAction(a[:]); ok {
			t.Fatalf("unsupported action%x", a)
		}
	}
	if patternFieldWidth(0x54) != 0 || patternRegister(0x54) != -1 {
		t.Fatal("pattern C3 unexpectedly expanded")
	}
}
func TestHWSC3CQAndMask(t *testing.T) {
	for _, reg := range []struct {
		field    uint16
		selector byte
		at       int
	}{{0x54, 147, 224}, {0x57, 142, 212}, {0x58, 143, 208}} {
		m, mem, _, uid, uar, sq, rtc, stc, _, _, _ := ownedNICGraph(t)
		st := stcModify(uid, stc, 5, 6, 6, 0)
		binary.BigEndian.PutUint16(st[48:], 0x1000|reg.field)
		mustCommand(t, m, 0xa01, st)
		other := steeringUID(t, m)
		bad := bytes.Clone(st)
		binary.BigEndian.PutUint16(bad[2:], other)
		ownerStatus(t, m, 0xa01, bad, 16, 3)
		w := gtaWQE(sq, rtc, 0, false, ethernetFrame())
		binary.BigEndian.PutUint32(w[20:], 3<<29)
		binary.BigEndian.PutUint32(w[32:], 5)
		clear(w[36:40])
		binary.BigEndian.PutUint32(w[92:], 0x81234567)
		copy(mem.data[0x50000:], w)
		binary.BigEndian.PutUint32(mem.data[0x31004:], 2)
		mem.failWrite = 0x4003f
		var db [8]byte
		binary.BigEndian.PutUint32(db[4:], sq<<8|1)
		if err := m.Write(uint64(uar)<<12|0x800, binary.LittleEndian.Uint64(db[:]), 8); err != nil {
			t.Fatal(err)
		}
		if err := m.HandleEvents(); err == nil {
			t.Fatal("CQ fault hidden")
		}
		if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 0 {
			t.Fatal("C3 rule installed before CQ")
		}
		mem.failWrite = ^uint64(0)
		resetGTAQueue(t, m, sq)
		userPostGTA(t, m, mem, uar, sq, w)
		if len(m.hwsLeaves[resourceKey{hwsRTC, rtc}].entries) != 1 {
			t.Fatal("C3 retry did not install")
		}
		ownerStatus(t, m, 0xa01, st, 16, 6)
		userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rtc, 2, true, ethernetFrame()))
		mustCommand(t, m, 0xa01, st)
		def := &hwsLeaf{}
		def.context[35] = reg.selector
		binary.BigEndian.PutUint32(def.context[116:], 0x00ff00ff)
		var match [512]byte
		binary.BigEndian.PutUint32(match[reg.at:], 0x81234567)
		tag, selectorErr := m.selectTag(def, match)
		if selectorErr != nil || binary.BigEndian.Uint32(tag[20:]) != 0x00230067 {
			t.Fatal("partial C3 mask")
		}
		for _, selector := range []byte{140, 141} {
			def.context[35] = selector
			if _, selectorErr := m.selectTag(def, match); selectorErr == nil {
				t.Fatal("unsupported neighboring SELECT expanded")
			}
		}
	}
}
