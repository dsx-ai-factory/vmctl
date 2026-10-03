// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "encoding/binary"

// Steering ownership is function-local and exact, including UID zero. Kernel
// roots cannot bind a userspace table. A kernel NIC_RX or FDB FTE can authorize a local
// userspace RTC destination through the existing verbs/DevX entry interface.
func (m *Model) steeringOwner(in []byte) (uint16, bool) {
	uid := binary.BigEndian.Uint16(in[2:4])
	return uid, uid == 0 || m.userContexts[uid]
}

// OFED ib/fs.c get_dests validates the caller's DevX table handle and turns
// a verbs root rule into a FLOW_TABLE_NUM destination. Core fs_cmd.c submits
// that FTE with kernel UID zero, while the destination keeps its DevX UID.
// This is kernel-authorized entry, not permission for a user to seize a root
// or reference another user's resources. Foreign/shared-vHCA paths need their
// own interfaces and remain rejected. Existing FTE references pin the target.
func (m *Model) kernelRTCEntry(from, to *flowTable, in, dest []byte) bool {
	return from.owner == 0 && (from.kind == 4 || from.kind == 0 || from.kind == 1) && from.kind == to.kind && from.vport == to.vport && !from.rtc && to.rtc && to.owner != 0 &&
		m.userContexts[to.owner] && m.parent == nil && m.sfSupported && m.switchID != 0 &&
		validFirmwareFlowCommand(0x936, in) && allZero(dest[4:]) &&
		get(to.context, "flow_table_context", "level") > get(from.context, "flow_table_context", "level")
}

// RTC attachment replacement obeys the same explicit modify selectors as
// userspace entries, including replacement with DROP or a firmware target.
func (m *Model) rtcEntry(entry *flowEntry) bool {
	if entry == nil {
		return false
	}
	for _, id := range entry.branches {
		if table := m.tables[id]; table != nil && table.rtc {
			return true
		}
	}
	if entry.kind != 1 {
		return false
	}
	table := m.tables[entry.destination]
	return table != nil && table.rtc
}

// OFED ib/fs.c selects the caller QP's TIR for a verbs RX flow and submits
// the firmware FTE as kernel UID zero. This authorizes one destination only;
// it does not let a userspace UID bind or replace a global root.
func (m *Model) kernelTIREntry(from *flowTable, entry *flowEntry, in, dest []byte) bool {
	tir := m.objects[resourceKey{0x900, entry.destination}]
	return from.owner == 0 && from.kind == 0 && !from.rtc && tir != nil &&
		tir.owner != 0 && m.userContexts[tir.owner] && validFirmwareFlowCommand(0x936, in) && allZero(dest[4:])
}
func (m *Model) ownedTIREntry(entry *flowEntry) bool {
	if entry == nil || entry.kind != 2 {
		return false
	}
	tir := m.objects[resourceKey{0x900, entry.destination}]
	return tir != nil && tir.owner != 0
}
