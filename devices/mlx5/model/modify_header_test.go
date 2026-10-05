// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func metadataAlloc(offset, length byte, data uint32) []byte {
	in := make([]byte, 24)
	in[12], in[15] = 4, 1
	binary.BigEndian.PutUint16(in[16:], 0x1051)
	in[18], in[19] = offset, length
	binary.BigEndian.PutUint32(in[20:], data)
	return in
}

func TestMetadataHeaderSetAndLifecycle(t *testing.T) {
	m, _ := sfManager(t)
	id := mustCommand(t, m, 0x940, metadataAlloc(16, 16, 0x1234))
	tables := make([]uint32, 2)
	groups := make([]uint32, 2)
	for i := range tables {
		in := make([]byte, 64)
		in[16], in[25] = 4, byte(i)
		tables[i] = mustCommand(t, m, 0x930, in)
		in = make([]byte, 1024)
		in[16] = 4
		binary.BigEndian.PutUint32(in[20:], tables[i])
		if i == 1 {
			in[63] = 8
			binary.BigEndian.PutUint32(in[64+236:], 0xffff0000)
		}
		groups[i] = mustCommand(t, m, 0x933, in)
	}
	for i := range tables {
		in := make([]byte, 840)
		in[16] = 4
		binary.BigEndian.PutUint32(in[20:], tables[i])
		ctx := in[64:]
		set(ctx, "flow_context", "group_id", uint64(groups[i]))
		set(ctx, "flow_context", "destination_list_size", 1)
		set(ctx, "flow_context", "action", 4)
		if i == 0 {
			set(ctx, "flow_context", "action", 0x44)
			set(ctx, "flow_context", "modify_header_id", uint64(id))
			binary.BigEndian.PutUint32(ctx[768:], tables[1])
			ctx[768] = 1
		} else {
			binary.BigEndian.PutUint32(section(ctx, "flow_context", "match_value")[236:], 0x12340000)
			binary.BigEndian.PutUint32(ctx[768:], 0xffff)
		}
		if i == 0 {
			set(ctx, "flow_context", "modify_header_id", 65)
			if out := firmware(t, m, 0x936, in, 16); out[0] != 3 {
				t.Fatalf("missing context accepted: %x", out[0])
			}
			if len(m.tables[tables[0]].entries) != 0 {
				t.Fatal("invalid reference installed a rule")
			}
			set(ctx, "flow_context", "modify_header_id", uint64(id))
			set(ctx, "flow_context", "action", 4)
			if out := firmware(t, m, 0x936, in, 16); out[0] != 3 {
				t.Fatalf("unselected context accepted: %x", out[0])
			}
			set(ctx, "flow_context", "action", 0x44)
		}
		mustCommand(t, m, 0x936, in)
	}
	initial := [512]byte{}
	binary.BigEndian.PutUint32(initial[236:], 0xdeadbeef)
	hit, match, lookupErr := m.walkFlow(tables[0], initial, nil)
	if lookupErr != nil {
		t.Fatal(lookupErr)
	}
	if hit == nil || hit.destination != 0xffff || binary.BigEndian.Uint32(match[236:]) != 0x1234beef {
		t.Fatalf("metadata did not select forwarding rule: hit=%+v c0=%x", hit, match[236:240])
	}
	if hit, err := m.lookupFlow(tables[1], initial); err != nil || hit != nil {
		t.Fatal("rule matched without metadata action")
	}
	// Exercise the real shared switch path, including Ethernet delivery. The
	// metadata changes must never alter the frame bytes themselves.
	uplink := &testLink{}
	m.link, m.fdbRoot = uplink, tables[0]
	frame := ethernetFrame()
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(uplink.tx) != 1 || !bytes.Equal(uplink.tx[0], frame) {
		t.Fatal("metadata-selected forwarding did not deliver original frame")
	}
	m.fdbRoot = tables[1]
	if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
		t.Fatal(err)
	}
	if len(uplink.tx) != 1 {
		t.Fatal("unmarked packet escaped metadata isolation")
	}
	free := make([]byte, 16)
	binary.BigEndian.PutUint32(free[8:], id)
	if out := firmware(t, m, 0x941, free, 16); out[0] != 6 {
		t.Fatalf("in-use context deletion status=%x", out[0])
	}
	del := make([]byte, 64)
	del[16] = 4
	binary.BigEndian.PutUint32(del[20:], tables[0])
	mustCommand(t, m, 0x938, del)
	mustCommand(t, m, 0x941, free)
	if out := firmware(t, m, 0x941, free, 16); out[0] != 5 {
		t.Fatalf("stale delete=%x", out[0])
	}
}

func TestMetadataHeaderValidation(t *testing.T) {
	for _, tc := range []struct {
		name string
		edit func([]byte)
	}{
		{"unsupported action", func(in []byte) { in[16] = 0x20 }},
		{"unsupported B SET", func(in []byte) { in[17] = 0x50 }},
		{"reserved offset bits", func(in []byte) { in[18] |= 0x80 }},
		{"reserved length bits", func(in []byte) { in[19] |= 0x80 }},
		{"overflow", func(in []byte) { in[18] = 17 }},
		{"egress not supported", func(in []byte) { in[12] = 2 }},
		{"empty actions", func(in []byte) { in[15] = 0 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, _ := sfManager(t)
			in := metadataAlloc(16, 16, 3)
			tc.edit(in)
			if out := firmware(t, m, 0x940, in, 16); out[0] != 3 {
				t.Fatalf("status=%x", out[0])
			}
			if len(m.modifyHeaders) != 0 {
				t.Fatal("invalid allocation mutated state")
			}
		})
	}
	m, _ := sfManager(t)
	for range modifyHeaderLimit {
		mustCommand(t, m, 0x940, metadataAlloc(0, 0, 0x12345678))
	}
	if out := firmware(t, m, 0x940, metadataAlloc(0, 0, 1), 16); out[0] != 0xf {
		t.Fatalf("exhaustion=%x", out[0])
	}
	match := [512]byte{}
	m.modifyHeaders[1].actions[0].apply(&match)
	if binary.BigEndian.Uint32(match[236:]) != 0x12345678 {
		t.Fatal("zero length did not encode 32 bits")
	}
	uid := mustCommand(t, m, 0xa04, make([]byte, 64))
	in := metadataAlloc(0, 0, 1)
	in[12] = 3
	binary.BigEndian.PutUint16(in[2:], uint16(uid))
	if out := firmware(t, m, 0x940, in, 16); out[0] != 3 {
		t.Fatalf("userspace ingress header accepted: %x", out[0])
	}
}

func TestMetadataHeaderResetAndTeardown(t *testing.T) {
	m, _ := sfManager(t)
	mustCommand(t, m, 0x940, metadataAlloc(0, 0, 1))
	if out := firmware(t, m, 0x103, make([]byte, 16), 16); out[0] != 6 {
		t.Fatalf("teardown ignored live modify-header context: %x", out[0])
	}
	m.Reset()
	if len(m.modifyHeaders) != 0 {
		t.Fatal("reset retained modify-header contexts")
	}
}

func TestMetadataHeaderOrderedActionsAndAtomicValidation(t *testing.T) {
	m, _ := sfManager(t)
	in := append(metadataAlloc(0, 0, 0xabcdef01), metadataAlloc(8, 8, 0x12)[16:]...)
	in[15] = 2
	id := mustCommand(t, m, 0x940, in)
	match := [512]byte{}
	for _, a := range m.modifyHeaders[id].actions {
		a.apply(&match)
	}
	if got := binary.BigEndian.Uint32(match[236:]); got != 0xabcd1201 {
		t.Fatalf("ordered partial writes=%08x", got)
	}
	in[24] = 0x20
	if out := firmware(t, m, 0x940, in, 16); out[0] != 3 {
		t.Fatalf("invalid second action=%x", out[0])
	}
	if len(m.modifyHeaders) != 1 {
		t.Fatal("partially validated action list allocated an object")
	}
}
