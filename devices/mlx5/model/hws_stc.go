// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "encoding/binary"

// modifySTC implements NEW_STC descriptor replacement, not packet execution.
// OFED hws/{prm.h,cmd.c,action.c} define the selector, action offsets and
// parameter layouts. RTC binding and WQE execution are separate interfaces.
func (m *Model) modifySTC(leaf *hwsLeaf, offset uint32, in, out []byte) error {
	if len(in) != 144 || offset >= leaf.count {
		m.resourceFailure(out, 3)
		return nil
	}
	ctx := in[16:]
	// EtherType SET can request reparse ALWAYS. Other actions retain IGNORE.
	// The immutable table_type is absent in MODIFY, as emitted by OFED cmd.c.
	if binary.BigEndian.Uint64(ctx[:8]) != 1 || !allZero(ctx[8:16]) || (ctx[16] != 0 && ctx[16] != 2) || ctx[17] != 0 || !allZero(ctx[20:32]) || !allZero(ctx[48:]) {
		m.resourceFailure(out, 3)
		return nil
	}
	position, action := ctx[18], ctx[19]
	if ctx[16] != 0 && action != 6 && action != 0x0e && action != 0x0b {
		m.resourceFailure(out, 3)
		return nil
	}
	param := ctx[32:48]
	target := binary.BigEndian.Uint32(param[:4])
	switch action {
	case 0x80: // JUMP_TO_STE_TABLE: indexed action entry, no hash lookup.
		if err := m.validateActionSTEJump(leaf.owner, leaf.context[17], position, param); err != nil {
			m.traceValidationError(err)
			m.resourceFailure(out, 3)
			return nil
		}

	case 0x12: // EXECUTE_ASO POLICER, return C5. FDB execution only.
		if leaf.context[17] != 0xa && leaf.context[17] != 0xb && leaf.context[17] != 0xc {
			m.resourceFailure(out, 2)
			return nil
		}
		object := m.meters[target]
		if position != 6 || param[4] != 0x52 || !allZero(param[5:]) || object == nil || object.owner != leaf.owner {
			m.resourceFailure(out, 3)
			return nil
		}

	case 0x0b: // ARG-backed packet-start IPv4/UDP/VXLAN encapsulation.
		argID := binary.BigEndian.Uint32(param[4:8])
		if position != 6 || param[0] != 0x48 || param[1] != 0 || param[2] != 0 || param[3] != headerInsertSize/2 || !allZero(param[8:]) || !m.validHeaderInsertBinding(leaf.owner, argID, 0, nil) {
			m.resourceFailure(out, 3)
			return nil
		}
	case 0x0e: // ACC_MODIFY_LIST: immutable pattern + argument allocation.
		argID := binary.BigEndian.Uint32(param[4:8])
		if position != 6 || !allZero(param[8:]) || !m.validPatternBinding(leaf.owner, target, argID, 0, nil) {
			m.resourceFailure(out, 3)
			return nil
		}
	case 5, 6: // Single COPY/SET at DW6; metadata edits never alter Ethernet bytes.
		ether := action == 6 && binary.BigEndian.Uint16(param[:2]) == 0x1003 && param[2] == 0 && param[3] == 16 && allZero(param[4:])
		_, metadata := parseHWSMetadataAction(param[:8])
		metadata = metadata && param[0]>>4 == map[byte]byte{5: 3, 6: 1}[action] && allZero(param[8:])
		if position != 6 || (!ether && !metadata) {
			m.resourceFailure(out, 3)
			return nil
		}
	case 0: // NOP, used in the default action slots.
		if (position != 0 && position != 5 && position != 6 && position != 7) || !allZero(param) {
			m.resourceFailure(out, 3)
			return nil
		}
	case 0x84:
		// DPDK mlx5dr.h and OFED mlx5hws.h document default MISS as
		// RX: Drop, TX: Wire. action.c maps MISS to ALLOW with no parameters.
		// Experimental live compatibility: nv_hws emits raw ALLOW for FDB
		// MISS (observed domain 0xa). Mapping a/b to manager delivery is
		// inferred from SWS dr_domain.c FDB defaults and public HWS fixups,
		// not a claim of verified raw silicon ALLOW semantics. The live vendor
		// also emits this MISS action in unified domain 0xc.
		if leaf.context[17] != 0 && leaf.context[17] != 1 && leaf.context[17] != 0xa && leaf.context[17] != 0xb && leaf.context[17] != 0xc {
			m.resourceFailure(out, 2)
			return nil
		}
		if position != 3 || !allZero(param) {
			m.resourceFailure(out, 3)
			return nil
		}
	case 0x83: // DROP at the HIT action slot.
		if position != 3 || !allZero(param) {
			m.resourceFailure(out, 3)
			return nil
		}
	case 0x87: // JUMP_TO_FLOW_TABLE_FDB_RX: explicit FDB direction transition.
		table := m.tables[target]
		if (leaf.context[17] != 0xa && leaf.context[17] != 0xb && leaf.context[17] != 0xc) || position != 3 || param[0] != 0 || !allZero(param[4:]) || table == nil || table.owner != leaf.owner || table.kind != 4 || table.vport != 0 || !table.rtc {
			m.resourceFailure(out, 3)
			return nil
		}
	case 0x82: // JUMP_TO_FT: reserved byte followed by a 24-bit FDB table ID.
		table := m.tables[target]
		if position != 3 || param[0] != 0 || !allZero(param[4:]) || table == nil || (table.owner != leaf.owner && !m.sharedAnchorTarget(leaf.owner, table)) || table.kind != hwsFlowTableKind(leaf.context[17]) {
			m.resourceFailure(out, 3)
			return nil
		}
	case 0x81: // NIC_RX/FDB_RX direct or indirect TIR destination; prm.h stc_ste_param_tir.
		tir := m.objects[resourceKey{0x900, target}]
		if (leaf.context[17] != 0 && leaf.context[17] != 0xa) || position != 3 || param[0] != 0 || !allZero(param[4:]) || tir == nil || tir.owner != leaf.owner {
			m.resourceFailure(out, 3)
			return nil
		}
		if !m.tirReceiveOwned(tir, leaf.owner, 0, false) {
			m.resourceFailure(out, 3)
			return nil
		}
	case 0x85, 0x86:
		if (leaf.context[17] == 0 || leaf.context[17] == 1) || position != 3 || !m.validSTCDestination(action, param) {
			m.resourceFailure(out, 3)
			return nil
		}
	case 0x0c: // TAG in DW5; no descriptor operands (action.c tag setter).
		if (leaf.context[17] != 0 && leaf.context[17] != 0xa) || position != 5 || !allZero(param) {
			m.resourceFailure(out, 3)
			return nil
		}
	case 0x14: // COUNTER, including an individual member of an owned bulk range.
		counter := m.flowCounters[target]
		if position != 0 || !allZero(param[4:]) || counter == nil || counter.owner != leaf.owner {
			m.resourceFailure(out, 3)
			return nil
		}
	default:
		// FDB ALLOW is translated by OFED to JUMP_TO_VPORT for the manager.
		// STE chaining, other edits, and ASO need further typed interfaces.
		m.resourceFailure(out, 2)
		return nil
	}
	if m.activeSTC(leaf, offset) {
		m.resourceFailure(out, 6)
		return nil
	}
	var stored [128]byte
	copy(stored[:], ctx)
	clear(stored[:8])
	stored[17] = leaf.context[17]
	leaf.actions[offset] = stored // Publish only after the entire descriptor validates.
	return nil
}

// stcReferences pins existing firmware objects across all allocated STC slots.
// Future RTC -> STC references must similarly prevent deleting a live range.
func (m *Model) stcReferences(action byte, base, count uint32) bool {
	for key, leaf := range m.hwsLeaves {
		if key.kind != hwsSTC || key.id%leaf.count != 0 {
			continue
		}
		for _, ctx := range leaf.actions {
			target := binary.BigEndian.Uint32(ctx[32:36])
			if ctx[19] == action && target >= base && target-base < count {
				return true
			}
		}
	}
	return false
}

// OFED hws/prm.h stc_ste_param_vport: owner VHCA (16), vport (16),
// owner-valid (1), reserved (95). Only the local switch domain is represented.
// OFED action.c converts FDB ALLOW to the manager's exact vport identity;
// it converts an uplink vport to action 0x86 with vport zero in BOTH FDB
// directions. Do not reinterpret host PF zero as "self" or accept 0xffff
// via 0x85: those would defeat the driver's explicit direction fixups.
func (m *Model) validSTCDestination(action byte, param []byte) bool {
	owner := binary.BigEndian.Uint16(param[:2])
	port := binary.BigEndian.Uint16(param[2:4])
	local := uint16(get(m.caps[:], "cmd_hca_cap", "vhca_id") & 0xffff)
	if param[4]&0x7f != 0 || !allZero(param[5:]) ||
		param[4]&0x80 != 0 && owner != local ||
		param[4]&0x80 == 0 && owner != 0 && owner != local {
		return false
	}
	if action == 0x86 {
		// Public DPDK clears the port; live nv_hws preserves WIRE_PORT.
		return port == 0 || port == 0xffff
	}
	return port != 0xffff && m.switchVportExists(port)
}

func (m *Model) stcReferencesVport(port uint16) bool {
	for key, leaf := range m.hwsLeaves {
		if key.kind != hwsSTC || key.id%leaf.count != 0 {
			continue
		}
		for _, ctx := range leaf.actions {
			if ctx[19] == 0x85 && binary.BigEndian.Uint16(ctx[34:36]) == port {
				return true
			}
		}
	}
	return false
}
