// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

func TestHWSC6C7FirmwareCrossCopy(t *testing.T) {
	for _, src := range []uint16{0x57, 0x58} {
		dst := uint16(0x57)
		if src == 0x57 {
			dst = 0x58
		}
		srcAt, dstAt := 212, 208
		if src == 0x58 {
			srcAt, dstAt = 208, 212
		}
		m, _ := sfManager(t)
		link := &testLink{}
		m.SetPacketLink(link)
		// A partial literal SET followed by full COPY out of source register uses the firmware
		// path, independent of the HWS runtime-DW7 SET contract.
		in := metadataAlloc(4, 12, 0xabc)
		in[17] = byte(src)
		in[15] = 2
		in = append(in, []byte{0x30, byte(src), 0, 0, 0, byte(dst), 0, 0}...)
		header := mustCommand(t, m, 0x940, in)
		root, rg := ownedTable(t, m, 0, 4, 0)
		gtaRoot(t, m, root)
		next := graphTable(t, m, 0, 1, false)
		group := steeringRequest(0, 1024)
		group[16], group[63] = 4, 8
		binary.BigEndian.PutUint32(group[20:], next)
		for _, at := range []int{srcAt, dstAt} {
			binary.BigEndian.PutUint32(group[64+at:], 0xffffffff)
		}
		ng := mustCommand(t, m, 0x933, group)
		rule := entryJump(0, next, ng, 0)
		binary.BigEndian.PutUint32(rule[832:], 0xffff)
		values := section(rule[64:], "flow_context", "match_value")
		for _, at := range []int{srcAt, dstAt} {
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
		binary.BigEndian.PutUint32(metadata[srcAt-208:], 0x33445678)
		packet := switchPacket{frame: ethernetFrame(), metadata: &metadata, registerB: 0xdeadbeef, flowTag: 0xabcdef}
		if _, err := m.forwardSwitch(packet); err != nil {
			t.Fatal(err)
		}
		if len(link.tx) != 1 {
			t.Fatal("firmware source register edit/copy did not forward")
		}
		input := switchMatch(packet)
		hit, after, evaluation, lookupErr := m.evaluateFlowTagged(root, input, packet.frame, time.Now(), packet.registerB, packet.flowTag)
		if lookupErr != nil {
			t.Fatal(lookupErr)
		}
		expected := input
		binary.BigEndian.PutUint32(expected[srcAt:], 0x3344abc8)
		binary.BigEndian.PutUint32(expected[dstAt:], 0x3344abc8)
		if hit == nil || after != expected || evaluation.registerB != packet.registerB || evaluation.flowTag != packet.flowTag || !bytes.Equal(evaluation.frame, packet.frame) {
			t.Fatal("source register firmware changed unrelated state")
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
	}
}

func TestHWSC6C7PatternAndHashRemainUnsupported(t *testing.T) {
	for _, field := range []uint16{0x57, 0x58} {
		if patternFieldWidth(field) != 0 || patternRegister(field) != -1 {
			t.Fatal("pattern register expanded")
		}
		a := []byte{0x30, 0x81, 0, 0, 0, byte(field), 0, 0}
		if _, ok := parseHWSMetadataAction(a); ok {
			t.Fatal("HASH destination expanded")
		}
	}
}
