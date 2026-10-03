// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

// Experimental HWS capabilities advertise the bounded execution implemented by
// this model, not complete hardware compatibility. Arbitrary parsing/edit chains
// and non-policer HWS ASO actions remain unsupported.
func (m *Model) experimentalHWSGates(group uint16, out []byte) {
	if out[0] != 0 || !m.sfSupported || m.switchID == 0 {
		return
	}
	switch group {
	case 0:
		// Real local paired queues with bounded device-owned packet storage.
		for name, value := range map[string]uint64{"hairpin": 1, "log_max_hairpin_queues": hairpinQueueLog, "log_max_hairpin_wq_data_sz": hairpinDataLog, "log_min_hairpin_wq_data_sz": hairpinMinDataLog, "log_max_hairpin_num_packets": hairpinPacketLog} {
			set(out[16:], "cmd_hca_cap", name, value)
		}
		// Bounded PD-owned counter allocation and registered-memory ASO reads.
		// Counter writes/clear through ASO remain explicitly unsupported.
		set(out[16:], "cmd_hca_cap", "alloc_flow_counter_pd", 1)
		set(out[16:], "cmd_hca_cap", "flow_counter_access_aso", 1)
		set(out[16:], "cmd_hca_cap", "flow_access_aso_opc_mod", uint64(flowCounterASOOpmod))
		// Bounded ARG storage and GTA_MOD_ARG writes for supported pattern actions.
		set(out[16:], "cmd_hca_cap", "general_obj_types", get(out[16:], "cmd_hca_cap", "general_obj_types")|uint64(1)<<hwsARG)
		set(out[16:], "cmd_hca_cap", "log_max_num_header_modify_argument", 10)
		set(out[16:], "cmd_hca_cap", "log_header_modify_argument_max_alloc", 10)
		// Allow the implemented shared-anchor commands; unsupported forms still fail.
		set(out[16:], "cmd_hca_cap", "shared_object_to_user_object_allowed", 1)
		set(out[16:], "cmd_hca_cap", "wqe_based_flow_table_update_cap", 1)
		set(out[16:], "cmd_hca_cap", "match_definer_format_supported", uint64(1)<<61)
	case 12:
		// Real FDB POLICER execution returns its color in C5 low byte.
		// Only the bounded single-bucket packet profile is currently accepted;
		// byte/two-bucket profiles fail explicitly. NIC ASO stays unsupported.
		out[16+3] |= 0x20
	case 0x20:
		out[16+20] = headerInsertSize // Backed bounded ARG encapsulation, byte limit.
		set(out[16:], "cmd_hca_cap_2", "flow_counter_bulk_log_max_alloc", flowCounterMaxLog)
		set(out[16:], "cmd_hca_cap_2", "flow_counter_bulk_log_granularity", 0)
	case 7, 8:
		// Existing firmware-managed metadata SET/COPY: eight operations per
		// context, 128 contexts shared by all owners and supported domains.
		// NIC_RX opens the verbs ioctl gate; each supported namespace has
		// its own allocation gate. RDMA_TX remains unsupported.
		set(out[80:144], "flow_table_prop_layout", "max_modify_header_actions", 8)
		set(out[80:144], "flow_table_prop_layout", "log_max_modify_header_context", 7)
		set(out[80:144], "flow_table_prop_layout", "ignore_flow_level_rtc_valid", 1)
		// RX/TX/FDB now execute bounded register SET/COPY and shared reparse.
		if group == 7 {
			out[16+0x20f] |= 0xfc
			out[16+0x38f] |= 0xfc
			tx := out[16+256 : 16+320]
			for name, value := range map[string]uint64{"ft_support": 1, "flow_modify_en": 1, "modify_root": 1, "identified_miss_table_mode": 1, "flow_table_modify": 1, "reset_root_to_default": 1, "log_max_ft_size": 16, "max_ft_level": 128, "log_max_ft_num": m.objectLimitLog(0x930), "log_max_destination": 0, "log_max_flow": 12, "reparse": 1, "flow_counter": 1, "max_modify_header_actions": 8, "log_max_modify_header_context": 7, "ignore_flow_level_rtc_valid": 1} {
				set(tx, "flow_table_prop_layout", name, value)
			}
			for _, sectionName := range []string{"ft_field_support", "ft_field_bitmask_support"} {
				for _, name := range []string{"outer_dmac", "outer_smac", "outer_ether_type", "metadata_reg_c_2", "metadata_reg_c_3", "metadata_reg_c_4", "metadata_reg_c_5", "metadata_reg_c_6", "metadata_reg_c_7"} {
					set(section(tx, "flow_table_prop_layout", sectionName), "flow_table_fields_supported", name, 1)
				}
			}
		} else {
			// Bounded same-owner FDB FLOW_TABLE replication, at most 16.
			set(out[80:144], "flow_table_prop_layout", "log_max_destination", 4)
			out[16+0x10f] |= 0xfc
		}
		set(out[80:144], "flow_table_prop_layout", "reparse", 1)
	case 0x1b:
		// PRM STC action bit71: explicit FDB_RX jump0x87, all FDB source domains.
		out[47] |= 0x80 // stc_action_type_127_64 low bit7 at payload byte31.
		// Backed BY_OFFSET updates with SELECT-hash lookup and always-hit slots.
		// Linear lookup remains unsupported.
		set(out[16:], "wqe_based_flow_table_cap", "rtc_hash_split_table", 1)
		set(out[16:], "wqe_based_flow_table_cap", "fdb_unified_en", 1)
		set(out[16:], "wqe_based_flow_table_cap", "rtc_reparse_mode", 2)
		set(out[16:], "wqe_based_flow_table_cap", "rtc_index_mode", 3)
		set(out[16:], "wqe_based_flow_table_cap", "ste_format", 0x10)
	}
}
