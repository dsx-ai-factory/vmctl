// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "encoding/binary"

// managedVport canonicalizes self before table identity checks. Only the
// e-switch manager may address another function's ingress steering namespace.
func (m *Model) managedVport(in []byte) (uint16, bool) {
	if !m.sfSupported || m.switchID == 0 || in[9] != 0 {
		return 0, false
	}
	port := binary.BigEndian.Uint16(in[10:12])
	switch in[8] {
	case 0:
		return m.managerVport(), port == 0
	case 0x80:
		return port, m.switchVportExists(port)
	default:
		return 0, false
	}
}

func (m *Model) flowVport(in []byte) (uint16, bool) {
	if in[16] == 3 {
		return m.managedVport(in)
	}
	return 0, in[8] == 0 && in[9] == 0 && binary.BigEndian.Uint16(in[10:12]) == 0 && (in[16] == 0 || in[16] == 1 || in[16] == 4 && m.sfSupported)
}

// Ingress ACL default misses ALLOW, as documented in OFED's
// esw/acl/ingress_ofld.c:esw_acl_ingress_prio_tag_create. An explicit DROP
// must remain distinguishable from a miss; an invalid/overlong walk fails shut.
func (m *Model) ingressMatch(packet switchPacket) ([512]byte, bool, error) {
	match := switchMatch(packet)
	root := m.ingressRoots[packet.source]
	if root == 0 {
		return match, true, nil
	}
	hit, match, end, err := m.walkFlowResult(root, match, nil)
	if err != nil {
		return match, false, err
	}
	return match, end == flowMiss || end == flowHit && hit.action&1 != 0, nil
}

// Only manager delivery currently carries the FDB metadata vector to NIC
// steering. SF/host links carry Ethernet frames and cannot enable this pass.
func (m *Model) managerReceiveMatch(match [512]byte) [512]byte {
	if !m.managerC0Pass {
		clear(match[236:240])
	}
	return match
}

func (m *Model) eswVportCommand(op uint16, in, out []byte) error {
	minIn, minOut := 16, 272
	if op == 0x753 {
		minIn, minOut = 272, 16
	}
	if len(in) < minIn {
		out[0] = 0x50
		return nil
	}
	if len(out) < minOut {
		out[0] = 0x51
		return nil
	}
	if !m.initialized {
		out[0] = 4
		return nil
	}
	port, valid := m.managedVport(in)
	uid, owned := m.steeringOwner(in)
	if !owned || uid != 0 && op != 0x752 || !valid || len(in) != minIn || !allZero(in[4:8]) {
		out[0] = 3
		return nil
	}
	if op == 0x752 {
		if !allZero(in[12:16]) {
			out[0] = 3
			return nil
		}
		clear(out[16:272])
		if port == m.managerVport() && m.managerC0Pass {
			out[17] = 1
		}
		return nil
	}
	// Only selector bit4 and register C0 are implemented. No VLAN manipulation
	// or steering ICM addresses are reported or silently accepted.
	if binary.BigEndian.Uint32(in[12:16]) != 0x10 || in[16] != 0 || in[17]&^byte(1) != 0 || !allZero(in[18:]) || port != m.managerVport() && in[17] != 0 {
		out[0] = 3
		return nil
	}
	if port == m.managerVport() {
		m.managerC0Pass = in[17] != 0
	}
	return nil
}

// Restrict ingress and userspace namespaces to the firmware-managed ABI implemented
// here. In particular, never accept foreign-e-switch roots, HWS/ICM contexts,
// custom match definers or field selectors while silently ignoring them.
func validFirmwareFlowCommand(op uint16, in []byte) bool {
	if !allZero(in[4:6]) || !allZero(in[17:21]) {
		return false
	}
	if op == 0x93c {
		if !allZero(in[12:15]) || in[15] != 1 {
			return false
		}
	} else if !allZero(in[12:16]) {
		return false
	}
	switch op {
	case 0x930, 0x93c:
		ctx := in[24:64]
		if len(in) != 64 || ctx[0] > 1 || ctx[2] != 0 || ctx[4] != 0 || !allZero(ctx[8:]) {
			return false
		}
		if op == 0x930 {
			return allZero(in[20:24])
		}
		// MODIFY_FLOW_TABLE may only replace its selected miss action and ID.
		return ctx[1] == 0 && ctx[3] == 0
	case 0x92f, 0x931:
		return len(in) == 64 && allZero(in[24:])
	case 0x933:
		return len(in) == 1024 && allZero(in[24:28]) && allZero(in[32:36]) && allZero(in[40:63]) && allZero(in[576:])
	case 0x934:
		return len(in) == 64 && allZero(in[28:])
	case 0x938:
		return len(in) == 64 && allZero(in[24:32]) && allZero(in[36:])
	case 0x936:
		mask := in[27]
		reserved := allZero(in[24:27])
		// The bounded FDB replication island uses same-level RTC targets.
		count := get(in[64:], "flow_context", "destination_list_size")
		if in[16] == 4 && count >= 2 && count <= 16 {
			reserved = in[24]&0x7f == 0 && allZero(in[25:27])
		}
		return reserved && allZero(in[28:32]) && allZero(in[36:64]) && mask&^byte(7) == 0 && (in[7] == 1 || mask == 0)
	}
	return false
}
