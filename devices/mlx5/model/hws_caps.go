// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

// hwsCapabilityQuery describes independent query groups; it does not enable
// the global WQE update gate. OFED hws/cmd.c queries GENERAL_DEVICE_2 even
// without that gate, and conditionally queries WQE_BASED_FLOW_TABLE afterward.
// Current and maximum are identical: none of these fields is configurable.
func (m *Model) hwsCapabilityQuery(group uint16, in, out []byte) {
	// Only the caller's own function is implemented. Never reinterpret a
	// foreign/EC-VF function selector as the manager, including for DevX UIDs.
	if len(in) != 16 || !allZero(in[4:6]) || !allZero(in[8:]) {
		m.resourceFailure(out, 3)
		return
	}
	if group == 0x20 {
		// All optional cap-2 extensions are absent: jumbo SELECT, cross-VHCA,
		// generate-WQE, header reformat and extended general-object advertising.
		return
	}
	if !m.sfSupported || m.switchID == 0 {
		m.resourceFailure(out, 2)
		return
	}
	// Describe only real bounded allocation limits. Mode/format/action masks
	// stay zero until their entire advertised NIC/FDB contract is supported.
	// This group is not a claim that vendor HWS context initialization succeeds.
	for name, value := range map[string]uint64{
		"log_max_num_ste": hwsSTECountLog, "log_max_num_stc": hwsSTCCountLog, "log_max_num_rtc": 8,
		"stc_alloc_log_max": hwsSTCAllocLog, "ste_alloc_log_max": hwsSTEAllocLog, "rtc_log_depth_max": 7,
	} {
		set(out[16:], "wqe_based_flow_table_cap", name, value)
	}
}
