// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"bytes"
	"testing"
)

// The live DPF broadcast rule forks into an RX-only table and a local-copy
// table. The RX-only table also has a bound TX RTC, but no TX entry. Inheriting
// the SF's original TX direction loses the uplink copy at that boundary.
func TestHWSFirmwareFanoutRXDestination(t *testing.T) {
	for _, txRule := range []bool{false, true} {
		t.Run(map[bool]string{false: "empty_tx", true: "competing_tx_drop"}[txRule], func(t *testing.T) {
			m, mem, link, uid, pd, _, _, _, tir := ownedReceiveFixture(t)
			sq := uint32(1)
			uar := get32(m.objects[resourceKey{0x904, sq}].context[48:], "wq", "uar_page")
			rx, rxSTC := fdbTIRGraph(t, m, uid, pd, 0xa, tir)
			mustCommand(t, m, 0xa01, stcModify(uid, rxSTC, 1, 0x86, 3, 0))
			tx, txSTC := fdbTIRGraph(t, m, uid, pd, 0xb, 0)
			mustCommand(t, m, 0xa01, stcModify(uid, txSTC, 1, 0x83, 3, 0))
			target := graphTable(t, m, uid, 254, true)
			mustCommand(t, m, 0x93c, rtcBind(uid, target, rx, tx))
			frame := ethernetFrame()
			userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, rx, 0, false, frame))
			if txRule {
				userPostGTA(t, m, mem, uar, sq, gtaWQE(sq, tx, 2, false, frame))
			}
			root, g := ownedTable(t, m, uid, 4, 254)
			sibling, _ := fanoutWireTable(t, m, uid)
			mustCommand(t, m, 0x936, fanoutRule(uid, root, g, []uint32{target, sibling}))
			m.fdbRoot = root
			if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 2 {
				t.Fatalf("firmware replicas: got %d wire copies, want 2 (RX-only destination plus sibling)", len(link.tx))
			}
			for _, got := range link.tx {
				if !bytes.Equal(got, frame) {
					t.Fatal("replica bytes changed")
				}
			}
			// An ordinary non-replicating path must still select TX, including its
			// explicit drop; do not implement a global RX preference or miss fallback.
			m.fdbRoot = target
			if _, err := m.forwardSwitch(switchPacket{source: 0, frame: frame}); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 2 {
				t.Fatal("ordinary TX lookup incorrectly used RX")
			}
		})
	}
}
