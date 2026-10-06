// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

import (
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/usage"
)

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
	return m.activeRQT != nil && m.activeRQT.Active(id)
}

func (m *Model) trackHWSRQT(entry *hwsEntry) {
	if entry == nil {
		return
	}
	if m.activeRQT == nil {
		m.activeRQT = usage.New[*hwsEntry, uint32]()
	}
	m.activeRQT.Remove(entry)
	if entry.flow.kind != 2 {
		return
	}
	tir := m.objects[resourceKey{0x900, entry.flow.destination}]
	if tir != nil && get(tir.context, "tirc", "disp_type") == 1 {
		m.activeRQT.Set(entry, get32(tir.context, "tirc", "indirect_table"))
	}
}
func (m *Model) untrackHWSRQT(entry *hwsEntry) {
	if m.activeRQT != nil {
		m.activeRQT.Remove(entry)
	}
}

// TIR modification is uncommon; move its live references only after commit.
func (m *Model) refreshTIRUsage(id uint32) {
	for key, rtc := range m.hwsLeaves {
		if key.kind != hwsRTC {
			continue
		}
		for _, e := range rtc.indexed {
			if e.flow.kind == 2 && e.flow.destination == id {
				m.trackHWSRQT(e)
			}
		}
		for _, e := range rtc.entries {
			if e.flow.kind == 2 && e.flow.destination == id {
				m.trackHWSRQT(e)
			}
		}
	}
}
