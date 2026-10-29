// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "math/bits"

// SetSwitchManager gives the DPU client its device-owned switch identity before
// HCA enablement. A zero identity leaves switch management unavailable.
func (m *Model) SetSwitchManager(guid uint64) {
	if !m.enabled && m.parent == nil {
		m.switchID = guid
		m.caps = m.maximumCaps()
		m.initPort()
	}
}

func (m *Model) maximumCaps() [256]byte {
	caps := generalCaps()
	set(caps[:], "cmd_hca_cap", "vhca_id", uint64(m.function)+1)
	if m.embedded {
		// Host PF/VFs own IDs 1 through MaxVFs+1. Keep the manager's ID
		// distinct and its devlink port indexes within the signed CLI range.
		set(caps[:], "cmd_hca_cap", "vhca_id", MaxVFs+2)
	}
	if m.switchID != 0 {
		// Real mlx5_core's eswitch-manager check requires both bits together;
		// an eswitch manager identity alone does not imply trusted host
		// functions, which is a separate host-provisioning concern below.
		set(caps[:], "cmd_hca_cap", "eswitch_manager", 1)
		set(caps[:], "cmd_hca_cap", "vport_group_manager", 1)
	}
	if m.hostFunctions != nil && !m.embedded && m.hostFunctions.trusted {
		set(caps[:], "cmd_hca_cap", "vport_group_manager", 1)
	}
	if m.sfSupported {
		set(caps[:], "cmd_hca_cap", "general_obj_types", 1<<meterObjectType)
		set(caps[:], "cmd_hca_cap", "qos", 1)
		set(caps[:], "cmd_hca_cap", "max_flow_counter_15_0", flowCounterLimit)
		set(caps[:], "cmd_hca_cap", "flow_counter_bulk_alloc", 1)
		set(caps[:], "cmd_hca_cap", "log_max_flow_counter_bulk", 7)
		// The PF owns the receive steering and queues for all representors.
		for name, kind := range map[string]uint16{
			"log_max_tir": 0x900, "log_max_rqt": 0x916,
			"log_max_cq": 0x400, "log_max_rq": 0x908, "log_max_sq": 0x904,
		} {
			set(caps[:], "cmd_hca_cap", name, m.objectLimitLog(kind))
		}
		if m.switchID != 0 {
			set(caps[:], "cmd_hca_cap", "vport_group_manager", 1)
		}
		for name, value := range map[string]uint64{
			"sf": 1, "max_num_sf": MaxSFs, "log_max_sf": 6,
			"sf_base_id": SFBaseID, "log_min_sf_size": 8,
			"vhca_state": 1, "event_on_vhca_state_allocated": 1,
			"event_on_vhca_state_active": 1, "event_on_vhca_state_in_use": 1,
			"event_on_vhca_state_teardown_request": 1,
		} {
			set(caps[:], "cmd_hca_cap", name, value)
		}
	}
	if m.sf != nil {
		set(caps[:], "cmd_hca_cap", "log_max_cq", m.objectLimitLog(0x400))
	}
	if m.parent != nil && m.sf == nil {
		for name, kind := range map[string]uint16{
			"log_max_cq": 0x400, "log_max_sq": 0x904, "log_max_rq": 0x908,
		} {
			set(caps[:], "cmd_hca_cap", name, m.objectLimitLog(kind))
		}
	}
	if m.hostPF() {
		for name, kind := range map[string]uint16{
			"log_max_tir": 0x900, "log_max_rqt": 0x916,
			"log_max_cq": 0x400, "log_max_sq": 0x904, "log_max_rq": 0x908,
		} {
			set(caps[:], "cmd_hca_cap", name, m.objectLimitLog(kind))
		}
	}
	return caps
}

func (m *Model) objectLimit(kind uint16) uint32 {
	if (m.sf != nil || m.parent != nil) && kind == 0x400 {
		// MTU changes open replacement channels before closing the old set.
		// Each channel needs RX, TX and two control CQs, plus a drop CQ.
		// Bound both sets by the device completion-vector budget.
		return 1 << bits.Len32(1+2*MSIXVectors*4-1)
	}
	if m.parent != nil && m.sf == nil {
		// VFs also need work queues for both old and replacement channels.
		// Each channel owns one RX queue, one TX queue and two control SQs.
		switch kind {
		case 0x904:
			return 1 << bits.Len32(2*MSIXVectors*3-1)
		case 0x908:
			return 1 << bits.Len32(1+2*MSIXVectors-1)
		}
	}
	if m.sfSupported {
		// Include the uplink and host representors. mlx5e builds receive
		// steering for every possible channel, even when only one is active.
		// MSI-X bounds that channel count independently of the guest CPU count.
		const vports = MaxSFs + MaxVFs + 3
		switch kind {
		case 0x900:
			// Eleven RSS TIRs, direct channels, and one PTP TIR per vport.
			return 1 << bits.Len32(vports*(11+MSIXVectors+1)-1)
		case 0x916:
			// One RSS RQT, direct channels, and one PTP RQT per vport.
			return 1 << bits.Len32(vports*(1+MSIXVectors+1)-1)
		case 0x930:
			return 1 << bits.Len32(vports*3-1)
		case 0x400:
			// Drop CQ plus RX, TX, control and async-control CQs per channel.
			return 1 << bits.Len32(vports*(1+MSIXVectors*4)-1)
		case 0x904:
			// One traffic class plus both internal-control SQs per channel.
			return 1 << bits.Len32(vports*MSIXVectors*3-1)
		case 0x908:
			// Drop RQ plus one receive queue per channel.
			return 1 << bits.Len32(vports*(1+MSIXVectors)-1)
		}
	}
	if m.hostPF() {
		// mlx5e opens one channel per CPU, up to the completion vectors. Each channel has RX, TX, XDP-SQ and two control
		// CQs and four SQs (TX, XDP and two control), plus a drop CQ and RQ for the function; an MTU change opens the
		// replacement set before closing the old one. Receive steering adds a direct and an XSK TIR and RQT per channel
		// to the RSS and PTP ones. Bound all of it by the vectors, not by the CPU count: 64 objects stopped a 24-CPU
		// host at CREATE_CQ.
		switch kind {
		case 0x400:
			return 1 << bits.Len32(1+2*MSIXVectors*5-1)
		case 0x904:
			return 1 << bits.Len32(2*MSIXVectors*4-1)
		case 0x908:
			return 1 << bits.Len32(1+2*MSIXVectors-1)
		case 0x900:
			return 1 << bits.Len32(11+1+2*MSIXVectors-1)
		case 0x916:
			return 1 << bits.Len32(1+1+2*MSIXVectors-1)
		}
	}
	return 64
}

// hostPF is the host-side PF of the device: no SFs (the DPU PFs declare them), not a VF or SF, not the DPU's embedded
// manager and not a DPU-side stand-in for a remote host function.
func (m *Model) hostPF() bool {
	return m.parent == nil && m.sf == nil && !m.sfSupported && !m.embedded && !m.remoteHostPort
}

func (m *Model) objectLimitLog(kind uint16) uint64 {
	// #nosec G115 -- bits.Len32 returns a nonnegative value no greater than 32.
	return uint64(bits.Len32(m.objectLimit(kind) >> 1))
}

// Switchdev's slow path still requires a firmware FDB: its rules send frames
// to software representors and inject their outgoing packets into a vport.
// No tunnel, header-rewrite, RDMA or packet-processing acceleration is claimed.
func (m *Model) switchCaps(group uint16, out []byte) {
	if m.switchID == 0 {
		out[0] = 2
		return
	}
	if m.embedded && group == 9 {
		// ESW_FUNCTIONS_CHANGED. The embedded manager owns vport 0xfffe,
		// but must not advertise an additional ECPF representor to itself.
		out[19] = 0x40
	}
	if m.sfSupported && group == 9 {
		// esw_uplink_ingress_acl (e_switch_cap bit8).
		out[17] |= 0x80
	}
	if !m.sfSupported || group != 8 {
		return
	}
	// C0 can pass from the FDB into the manager NIC receive pipeline. Other
	// vports explicitly reject a nonzero pass mask until their links carry it.
	out[16] = 1
	m.ingressCaps(out)
	properties := out[16+64 : 16+128]
	for name, value := range map[string]uint64{
		"ft_support": 1, "flow_modify_en": 1, "modify_root": 1,
		"identified_miss_table_mode": 1, "flow_table_modify": 1,
		"reset_root_to_default": 1, "log_max_ft_size": m.flowTableMaxLogSize(4),
		"max_ft_level": 255, "log_max_ft_num": m.objectLimitLog(0x930),
		"log_max_destination": 0, "log_max_flow": 12,
		"execute_aso": 1, "flow_counter": 1, "log_max_flow_counter": 0,
		"ignore_flow_level": 1,
	} {
		set(properties, "flow_table_prop_layout", name, value)
	}
	for _, sectionName := range []string{"ft_field_support", "ft_field_bitmask_support"} {
		supported := section(properties, "flow_table_prop_layout", sectionName)
		for _, name := range []string{"outer_dmac", "source_eswitch_port", "metadata_reg_c_0", "metadata_reg_c_1", "metadata_reg_c_2", "metadata_reg_c_3", "metadata_reg_c_4", "metadata_reg_c_5", "metadata_reg_c_6", "metadata_reg_c_7"} {
			set(supported, "flow_table_fields_supported", name, 1)
		}
	}
}

// Ingress ACLs support firmware-managed ALLOW/DROP and SET-C0 only. Keep HWS,
// VLAN manipulation, counters, ASO and egress ACL capabilities unset.
func (m *Model) ingressCaps(out []byte) {
	properties := out[16+128 : 16+192]
	for name, value := range map[string]uint64{
		"ft_support": 1, "flow_modify_en": 1, "modify_root": 1,
		"identified_miss_table_mode": 1, "flow_table_modify": 1, "reset_root_to_default": 1,
		"log_max_ft_size": 16, "max_ft_level": 64, "log_max_ft_num": m.objectLimitLog(0x930),
		"log_max_modify_header_context": 7, "max_modify_header_actions": 8, "log_max_flow": 12,
	} {
		set(properties, "flow_table_prop_layout", name, value)
	}
	for _, name := range []string{"ft_field_support", "ft_field_bitmask_support"} {
		supported := section(properties, "flow_table_prop_layout", name)
		for _, field := range []string{"outer_dmac", "metadata_reg_c_0"} {
			set(supported, "flow_table_fields_supported", field, 1)
		}
	}
}
