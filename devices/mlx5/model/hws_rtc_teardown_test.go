// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"testing"
)

func TestHWSUnboundPopulatedRTCDestroy(t *testing.T) {
	for _, indexed := range []bool{false, true} {
		t.Run(map[bool]string{false: "hash", true: "indexed"}[indexed], func(t *testing.T) {
			m, mem, link, sq, rtc, table := offsetFixture(t)
			leaf := m.hwsLeaves[resourceKey{hwsRTC, rtc}]
			if indexed {
				postGTA(t, m, mem, sq, offsetWQE(sq, rtc, 0, 0, false))
			} else {
				leaf.context[16] &^= 0xc0
				leaf.context[21] = 0
				if !m.validRTC(0, leaf.context[:]) {
					t.Fatal("invalid hash RTC fixture")
				}
				postGTA(t, m, mem, sq, gtaWQE(sq, rtc, 0, false, ethernetFrame()))
			}
			if len(leaf.entries)+len(leaf.indexed) != 1 {
				t.Fatal("entry not installed")
			}
			stc := binary.BigEndian.Uint32(leaf.context[32:36])
			foreign := steeringUID(t, m)
			ownerStatus(t, m, 0xa03, hwsRequest(foreign, hwsRTC, rtc, 16), 16, 3)
			ste := m.hwsLeaves[resourceKey{hwsSTE, binary.BigEndian.Uint32(leaf.context[36:40])}]
			neighbor := &hwsEntry{slot: ste.count - 1}
			ste.slots[neighbor.slot] = neighbor
			destroy := hwsRequest(0, hwsRTC, rtc, 16)
			assertDestroyReference(t, m, 0xa03, destroy)
			if m.hwsLeaves[resourceKey{hwsRTC, rtc}] != leaf {
				t.Fatal("bound rejection changed RTC")
			}
			mustCommand(t, m, 0x93c, rtcBind(0, table, 0, 0))
			ownerStatus(t, m, 0xa03, destroy, 16, 0)
			if m.hwsLeaves[resourceKey{hwsRTC, rtc}] != nil {
				t.Fatal("destroy retained RTC")
			}
			if _, err := m.forwardSwitch(switchPacket{frame: ethernetFrame()}); err != nil {
				t.Fatal(err)
			}
			if len(link.tx) != 0 {
				t.Fatal("destroyed RTC still forwards")
			}
			ownerStatus(t, m, 0xa03, destroy, 16, 5)
			if len(ste.slots) != 1 || ste.slots[neighbor.slot] != neighbor {
				t.Fatal("RTC destroy retained owned slots or removed unrelated slot")
			}
			// Destroying the owning RTC also releases entry references to STCs.
			mustCommand(t, m, 0xa01, stcModify(0, stc, 1, 0x83, 3, 0))
		})
	}
}
