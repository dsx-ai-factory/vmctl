// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
	"time"
)

func TestRootModifyCapabilityContract(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	for _, group := range []uint16{7, 8} {
		for _, current := range []uint16{0, 1} {
			for _, owner := range []uint16{0, uid} {
				in := steeringRequest(owner, 16)
				binary.BigEndian.PutUint16(in[6:], group<<1|current)
				out := ownerStatus(t, m, 0x100, in, 4112, 0)
				if out[80+5] != 7 || out[80+6] != 8 {
					t.Fatalf("group%d mode%d modify limits %x want0708", group, current, out[85:87])
				}
				if group == 7 {
					if out[16+256+5] != 7 || out[16+256+6] != 8 {
						t.Fatal("NIC_TX modify limit missing")
					}
					if out[16+320+5] != 0 || out[16+320+6] != 0 {
						t.Fatal("RDMA_TX modify limits broadened")
					}
				}
			}
		}
	}
	// Same successful query from a function without switch-manager authority
	// must not acquire the experimental root modify capability.
	m.switchID = 0
	for _, group := range []uint16{7, 8} {
		in := make([]byte, 16)
		binary.BigEndian.PutUint16(in[6:], group<<1|1)
		out := firmware(t, m, 0x100, in, 4112)
		if out[0] == 0 && (out[85] != 0 || out[86] != 0 || group == 7 && (out[277] != 0 || out[278] != 0)) {
			t.Fatal("non-manager advertised root modify contexts")
		}
	}
}
func capturedC0Modify(uid uint16, kind byte, n int) []byte {
	in := steeringRequest(uid, 16+8*n)
	in[12], in[15] = kind, byte(n)
	for i := 0; i < n; i++ {
		copy(in[16+8*i:], []byte{0x10, 0x51, 0, 0x10, 0, 0, 0, 1})
	}
	return in
}
func TestRootModifyCapturedPartialC0Packet(t *testing.T) {
	m, _ := sfManager(t)
	link := &testLink{}
	m.SetPacketLink(link)
	header := mustCommand(t, m, 0x940, capturedC0Modify(0, 4, 1))
	root, rg := ownedTable(t, m, 0, 4, 0)
	gtaRoot(t, m, root)
	table := make([]byte, 64)
	table[16], table[25] = 4, 1
	next := mustCommand(t, m, 0x930, table)
	group := make([]byte, 1024)
	group[16], group[63] = 4, 8
	binary.BigEndian.PutUint32(group[20:], next)
	binary.BigEndian.PutUint32(group[64+236:], 0xffffffff)
	binary.BigEndian.PutUint32(group[64+232:], 0xffffffff)
	ng := mustCommand(t, m, 0x933, group)
	rule := entryJump(0, next, ng, 0)
	binary.BigEndian.PutUint32(rule[832:], 0xffff)
	match := section(rule[64:], "flow_context", "match_value")
	binary.BigEndian.PutUint32(match[236:], 0xaabb0001)
	binary.BigEndian.PutUint32(match[232:], 0xdeadbeef)
	mustCommand(t, m, 0x936, rule)
	jump := entryJump(0, root, rg, next)
	set(jump[64:], "flow_context", "action", 0x44)
	set(jump[64:], "flow_context", "modify_header_id", uint64(header))
	mustCommand(t, m, 0x936, jump)
	ownerStatus(t, m, 0x941, resourceIn(0, header), 16, 6)
	frame := ethernetFrame()
	var metadata [32]byte
	binary.BigEndian.PutUint32(metadata[28:], 0xaabbccdd)
	binary.BigEndian.PutUint32(metadata[24:], 0xdeadbeef)
	packet := switchPacket{source: 0xffff, frame: frame, metadata: &metadata, registerB: 0xfedcba98}
	if _, err := m.forwardSwitch(packet); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 || !bytes.Equal(link.tx[0], frame) {
		t.Fatal("captured partialSET did not preserve upperC0 andC1 for next match")
	}
	input, ok, lookupErr := m.ingressMatch(packet)
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	if !ok {
		t.Fatal("ingress failed")
	}
	hit, after, evaluation, lookupErr := m.evaluateFlowWithRegisterB(root, input, frame, time.Now(), packet.registerB)
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	if hit == nil || binary.BigEndian.Uint32(after[236:]) != 0xaabb0001 || binary.BigEndian.Uint32(after[232:]) != 0xdeadbeef || evaluation.registerB != 0xfedcba98 || !bytes.Equal(evaluation.frame, frame) {
		t.Fatal("partialSET corrupted packet metadata")
	}
	binary.BigEndian.PutUint32(metadata[28:], 0xbbbbccdd)
	if _, err := m.forwardSwitch(packet); err != nil {
		t.Fatal(err)
	}
	if len(link.tx) != 1 {
		t.Fatal("partialSET erased upper16")
	}
	del := make([]byte, 64)
	del[16] = 4
	binary.BigEndian.PutUint32(del[20:], root)
	mustCommand(t, m, 0x938, del)
	mustCommand(t, m, 0x941, resourceIn(0, header))
}
func TestRootModifyAdvertisedBoundsShared(t *testing.T) {
	m, _ := sfManager(t)
	uid := steeringUID(t, m)
	other := steeringUID(t, m)
	for _, kind := range []byte{0, 1, 4} {
		id := mustCommand(t, m, 0x940, capturedC0Modify(uid, kind, 8))
		ownerStatus(t, m, 0x941, resourceIn(other, id), 16, 3)
		mustCommand(t, m, 0x941, resourceIn(uid, id))
		ownerStatus(t, m, 0x940, capturedC0Modify(uid, kind, 9), 16, 3)
		bad := capturedC0Modify(uid, kind, 2)
		bad[24] = 0x20
		ownerStatus(t, m, 0x940, bad, 16, 3)
		if len(m.modifyHeaders) != 0 {
			t.Fatal("unsupported action partially allocated context")
		}
	}
	for i := 0; i < 128; i++ {
		owner, kind := uid, []byte{0, 1, 4}[i%3]
		if i%2 != 0 {
			owner = other
		}
		mustCommand(t, m, 0x940, capturedC0Modify(owner, kind, 1))
	}
	ownerStatus(t, m, 0x940, capturedC0Modify(uid, 0, 1), 16, 0xf)
	ownerStatus(t, m, 0x940, capturedC0Modify(other, 4, 1), 16, 0xf)
	ownerStatus(t, m, 0x940, capturedC0Modify(other, 1, 1), 16, 0xf)
	mustCommand(t, m, 0x941, resourceIn(uid, 1))
	if got := mustCommand(t, m, 0x940, capturedC0Modify(other, 4, 1)); got != 1 {
		t.Fatal("released globalcontext not reusable")
	}
}
