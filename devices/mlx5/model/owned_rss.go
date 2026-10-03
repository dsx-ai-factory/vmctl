// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import "encoding/binary"

// A TIR's entire indirection table must satisfy the installing RTC's receive
// protection domain, not just the member selected by the current packet.
func (m *Model) tirReceiveOwned(tir *nicObject, uid uint16, pd uint32, checkPD bool) bool {
	valid := func(id uint32) bool {
		rq := m.objects[resourceKey{0x908, id}]
		return rq != nil && rq.owner == uid && (!checkPD || rq.hairpin || len(rq.context) >= 240 && get32(rq.context[48:], "wq", "pd") == pd)
	}
	if get(tir.context, "tirc", "disp_type") == 0 {
		return valid(get32(tir.context, "tirc", "inline_rqn"))
	}
	rqt := m.objects[resourceKey{0x916, get32(tir.context, "tirc", "indirect_table")}]
	if rqt == nil || rqt.owner != uid || len(rqt.context) < 244 {
		return false
	}
	for at := 240; at < len(rqt.context); at += 4 {
		if !valid(binary.BigEndian.Uint32(rqt.context[at:]) & 0xffffff) {
			return false
		}
	}
	return true
}

// Freeze the member list while a queued HWS rule uses it: replacing a member
// must not bypass the PD checks performed at rule installation. Deleting all
// referencing rules releases this restriction without destroying the TIR.
func (m *Model) hwsRQTActive(id uint32) bool {
	for key, rtc := range m.hwsLeaves {
		if key.kind != hwsRTC {
			continue
		}
		uses := func(e *hwsEntry) bool {
			if e.flow.kind != 2 {
				return false
			}
			tir := m.objects[resourceKey{0x900, e.flow.destination}]
			return tir != nil && get(tir.context, "tirc", "disp_type") == 1 && get32(tir.context, "tirc", "indirect_table") == id
		}
		for _, e := range rtc.entries {
			if uses(e) {
				return true
			}
		}
		for _, e := range rtc.indexed {
			if uses(e) {
				return true
			}
		}
	}
	return false
}
