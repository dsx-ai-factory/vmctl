// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestHWSNICAllowIsTerminalDrop(t *testing.T) {
	m, mem, link, uid, uar, sqn, rtc, stc, target, root, group := ownedNICGraph(t)
	mustCommand(t, m, 0xa01, stcModify(uid, stc, 1, 0x84, 3, 0))
	fallback, fg := ownedTable(t, m, uid, 0, 2)
	fwd := nicEntryJump(uid, fallback, fg, 1)
	binary.BigEndian.PutUint32(fwd[832:], 2<<24|1)
	mustCommand(t, m, 0x936, fwd)
	miss := missModify(uid, target, 1, fallback, 0, 0)
	miss[16] = 0
	mustCommand(t, m, 0x93c, miss)
	mustCommand(t, m, 0x936, nicEntryJump(0, root, group, target))
	frame := ethernetFrame()
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 0, false, frame))
	before := bytes.Clone(mem.data[0x60000:0x65000])
	cq := m.cqs[1].producer
	receive := func() {
		t.Helper()
		link.rx = append(link.rx, frame)
		if err := m.HandleEvents(); err != nil {
			t.Fatal(err)
		}
	}
	receive()
	if m.cqs[1].producer != cq || !bytes.Equal(before, mem.data[0x60000:0x65000]) || m.objects[resourceKey{0x908, 1}].consumer != 0 {
		t.Fatal("ALLOW delivered through fallback or changed receive memory")
	}
	// Deleting the hit exposes the configured miss destination; buffers were live.
	userPostGTA(t, m, mem, uar, sqn, gtaWQE(sqn, rtc, 2, true, frame))
	receive()
	if m.cqs[1].producer != cq+2 || !bytes.Equal(mem.data[0x60ffa:0x61000], frame[:6]) {
		t.Fatal("rule removal did not expose real receive miss")
	}
	revoke := make([]byte, 64)
	binary.BigEndian.PutUint32(revoke[20:], root)
	mustCommand(t, m, 0x938, revoke)
	copy(mem.data[0x52010:0x52020], mem.data[0x52000:0x52010])
	binary.BigEndian.PutUint32(mem.data[0x32000:], 2)
	receive()
	if m.cqs[1].producer != cq+2 {
		t.Fatal("revoked root received")
	}
	for _, bad := range [][]byte{stcModify(uid, stc, 1, 0x84, 5, 0), stcModify(uid, stc, 1, 0x84, 3, 1)} {
		ownerStatus(t, m, 0xa01, bad, 16, 3)
	}
}
