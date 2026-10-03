// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

// An interrupt-driven user waits only after arming and checking its CQ again.
// A completion on either side of the arm must produce exactly one wakeup.
func TestUserCQInterruptRearmRace(t *testing.T) {
	for _, beforeArm := range []bool{false, true} {
		name := "completion after arm"
		if beforeArm {
			name = "completion before arm"
		}
		t.Run(name, func(t *testing.T) {
			m, mem, in, _ := userCQFixture(t)
			id := mustCommand(t, m, 0x400, in)
			cq := m.cqs[id]
			eqid := byte(get(cq.context[:], "cqc", "c_eqn_or_apu_element"))
			eq := m.eqs[eqid]
			var db [8]byte
			binary.BigEndian.PutUint32(db[4:], id)
			for cycle := uint32(0); cycle < 3; cycle++ {
				binary.BigEndian.PutUint32(mem.data[cq.doorbell:], cycle)
				m.armEQ(eq.uar, uint32(eqid)<<24|cycle, true)
				if got := m.MSIXPending(); got != 0 {
					t.Fatalf("idle EQ generated IRQ: %x", got)
				}
				binary.BigEndian.PutUint32(db[:], cycle)
				if beforeArm {
					if err := m.completePacket(id, [64]byte{}); err != nil {
						t.Fatal(err)
					}
					if m.MSIXPending() != 0 {
						t.Fatal("unarmed CQ generated IRQ")
					}
				}
				if err := m.armCQ(get32(cq.context[:], "cqc", "uar_page"), db); err != nil {
					t.Fatal(err)
				}
				if !beforeArm {
					if m.MSIXPending() != 0 {
						t.Fatal("empty CQ generated IRQ")
					}
					if err := m.completePacket(id, [64]byte{}); err != nil {
						t.Fatal(err)
					}
				}
				if got := m.MSIXPending(); got != 1<<eq.vector {
					t.Fatalf("completion lost its wakeup: %x", got)
				}
				if m.MSIXPending() != 0 || cq.armed {
					t.Fatal("completion notification was not one-shot")
				}
				if eq.producer != cycle+1 {
					t.Fatal("wrong completion-event count")
				}
				offset := 0x20000 + int(cycle)*64
				if got := binary.BigEndian.Uint32(mem.data[offset+56 : offset+60]); got != id {
					t.Fatalf("wrong CQ in event: %d", got)
				}
			}
		})
	}
}
