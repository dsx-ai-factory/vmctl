// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package model

// Linux bridge offload partitions a 2^20-index FDB into VLAN and MAC groups.
// Sparse indices do not reserve entries: log_max_flow and the 4096 populated
// entry limit remain unchanged, as do NIC and ingress-ACL index ranges.
func (m *Model) flowTableMaxLogSize(kind byte) uint64 {
	if kind == 4 && m.sfSupported && m.switchID != 0 {
		return 20
	}
	return 16
}

// QUERY_HCA_CAP exposes log_max_ft_num independently in the NIC_RX, FDB,
// and ingress ACL flow_table_prop_layout structures. Their advertised budgets
// must not compete for one aggregate ID range. IDs remain globally unique
// because command references use this model's shared table map.
func (m *Model) freeFlowTableID(kind byte) uint32 {
	if kind != 0 && kind != 1 && kind != 3 && kind != 4 {
		return 0
	}
	limit := m.objectLimit(0x930)
	var used uint32
	for _, table := range m.tables {
		if table.kind == kind {
			used++
		}
	}
	for key, life := range m.resourceLife {
		if key.kind == 0x930 && life.retired && life.tableKind == kind {
			used++
		}
	}
	if used >= limit {
		return 0
	}
	// Four implemented table types, each bounded by its advertised capacity.
	for id := uint32(1); id <= 4*limit; id++ {
		if m.tables[id] == nil && !m.resourceRetired(resourceKey{0x930, id}) {
			return id
		}
	}
	return 0
}
