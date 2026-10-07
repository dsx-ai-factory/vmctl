// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/commandcapture"
)

const (
	opEnableHCA       = 0x104
	opDisableHCA      = 0x105
	opQueryPages      = 0x107
	opManagePages     = 0x108
	opQueryISSI       = 0x10a
	opSetISSI         = 0x10b
	opAllocQCounter   = 0x771
	opDeallocQCounter = 0x772
	opQueryQCounter   = 0x773
)

// dispatch validates complete command buffers before changing function state.
// Unimplemented commands and capability groups fail with BAD_OP.
func (m *Model) dispatch(input, output []byte) (err error) {
	if finish := commandcapture.Begin(m.CaptureAttachment, uint32(get(m.caps[:], "cmd_hca_cap", "vhca_id")), input, len(output)); finish != nil {
		defer func() { finish(output, err) }()
	}
	opcode := binary.BigEndian.Uint16(input[:2])
	modifier := binary.BigEndian.Uint16(input[6:8])
	defer func() {
		if output[0] == 0 {
			m.recordResourceMutation(opcode, modifier, input, output)
		}
	}()
	if m.ResourceTrace != nil {
		wireInput := input
		defer func() {
			if output[0] == 0 && !m.ResourceTraceAll {
				return
			}
			m.ResourceTrace("mlx5 lifecycle vhca=%d opcode=%#x modifier=%#x uid=%d status=%#x request=%x response=%x", get(m.caps[:], "cmd_hca_cap", "vhca_id"), opcode, modifier, binary.BigEndian.Uint16(wireInput[2:4]), output[0], wireInput[:min(len(wireInput), 64)], output[:min(len(output), 64)])
			if output[0] == 6 || output[0] == 0xf {
				m.traceResourceInventory()
			}
		}()
	}
	if m.Trace != nil {
		wireInput := input
		defer func() { m.Trace(opcode, modifier, wireInput, len(output), output[0]) }()
	}
	if opcode >= 0x500 && opcode <= 0x504 || opcode == 0x50a {
		return m.kernelUMRQP(opcode, input, output)
	}
	if opcode == 0x705 || opcode == 0x706 || opcode == 0x90c || opcode == 0x90e {
		return m.kernelReceiveResource(opcode, input, output)
	}
	if opcode == 0xa08 || opcode == 0xa0a {
		return m.userMemoryCommand(opcode, input, output)
	}
	if opcode == 0xa04 || opcode == 0xa06 {
		return m.userContextCommand(opcode, input, output)
	}
	if opcode >= 0xa00 && opcode <= 0xa03 && modifier == meterObjectType {
		return m.meterCommand(opcode, input, output)
	}
	if opcode >= 0xa00 && opcode <= 0xa03 && hwsLeafType(modifier) {
		return m.hwsLeafCommand(opcode, input, output)
	}
	if binary.BigEndian.Uint16(input[2:4]) == sharedSteeringUID {
		if _, ok := flowCommands[opcode]; ok {
			return m.flowCommand(opcode, input, output)
		}
	}
	// Dispatch owned userspace objects without erasing their UID. Only generic
	// read-only capability queries are normalized below; privileged switch roots
	// and ingress configuration remain kernel-only.
	if uid := binary.BigEndian.Uint16(input[2:4]); uid != 0 {
		sharedResource := uid == 0xffff && (opcode == 0x301 || opcode == 0x302 || opcode == 0x303 ||
			opcode == opAllocQCounter || opcode == opDeallocQCounter || opcode == opQueryQCounter)
		if !sharedResource {
			if !m.userContexts[uid] {
				m.resourceFailure(output, 3)
				return nil
			}
			if opcode == 0x800 || opcode == 0x801 || opcode == 0x802 || opcode == 0x803 || opcode == 0x816 || opcode == 0x817 {
				if len(input) != 16 || len(output) < 16 || !allZero(input[4:8]) || input[8] != 0 || !allZero(input[12:]) || (opcode&1 == 0 && !allZero(input[8:12])) {
					m.resourceFailure(output, 3)
					return nil
				}
				if !m.initialized {
					m.resourceFailure(output, 4)
					return nil
				}
				m.resourceCommand(opcode, input, output)
				return nil
			}
			if opcode >= 0x200 && opcode <= 0x202 {
				return m.registeredKeyCommand(opcode, input, output)
			}
			if opcode >= 0x900 && opcode <= 0x903 || opcode >= 0x908 && opcode <= 0x90b {
				return m.ownedReceiveCommand(opcode, input, output)
			}
			if opcode >= 0x400 && opcode <= 0x402 || opcode >= 0x904 && opcode <= 0x907 {
				return m.devxQueueCommand(opcode, input, output)
			}
			if (opcode >= 0x900 && opcode <= 0x90b) || (opcode >= 0x916 && opcode <= 0x919) || opcode == 0x400 || opcode == 0x401 || opcode == 0x402 || opcode == 0x912 || opcode == 0x914 || opcode == 0x915 {
				return m.nicCommand(opcode, input, output)
			}
			if opcode == 0x752 {
				return m.eswVportCommand(opcode, input, output)
			}
			if _, ok := flowCommands[opcode]; ok && opcode != 0x92f {
				return m.flowCommand(opcode, input, output)
			}
			if opcode == 0x940 || opcode == 0x941 {
				return m.modifyHeaderCommand(opcode, input, output)
			}
			if opcode >= 0x939 && opcode <= 0x93b {
				return m.flowCounterCommand(opcode, input, output)
			}
			if opcode != 0x100 {
				m.resourceFailure(output, 2)
				return nil
			}
		}
		input = bytes.Clone(input)
		clear(input[2:4])
	}
	minIn, minOut := 16, 16
	switch opcode {
	case opEnableHCA, opDisableHCA:
		minOut = 12
	case opQueryISSI:
		minOut = 112
	case opQueryPages, opManagePages, opSetISSI, 0x103, 0x302, 0x800, 0x801, 0x802, 0x803, 0x80e, 0x80f, 0x816, 0x817:
	case 0x100:
		defer func() {
			if input[8] == 0 && input[9] == 0 && binary.BigEndian.Uint16(input[10:12]) == 0 {
				m.experimentalHWSGates(modifier>>1, output)
			}
		}()
		minOut = 4112
	case 0x109:
		minIn = 4112
	case 0x101:
		minOut = 272
	case 0x102:
		minIn = 32
	case 0x203:
		minOut = 32
	case 0x301:
		minIn = 280
	case 0x303:
		minOut = 272
	case 0x805:
		minIn, minOut = 32, 32
	default:
		if opcode == 0x752 || opcode == 0x753 {
			return m.eswVportCommand(opcode, input, output)
		}
		if opcode == 0x940 || opcode == 0x941 {
			return m.modifyHeaderCommand(opcode, input, output)
		}
		if opcode >= 0x939 && opcode <= 0x93b {
			return m.flowCounterCommand(opcode, input, output)
		}
		if opcode >= 0xa00 && opcode <= 0xa03 {
			return m.meterCommand(opcode, input, output)
		}
		if opcode == 0x765 {
			return m.queryEthernetPKeys(input, output)
		}
		if opcode == 0x740 {
			return m.queryHostFunctions(input, output)
		}
		if opcode == opAllocQCounter || opcode == opDeallocQCounter || opcode == opQueryQCounter {
			return m.qCounterCommand(opcode, input, output)
		}
		if opcode == opAllocSF || opcode == opDeallocSF || opcode == opQueryVHCA || opcode == opModifyVHCA {
			return m.sfCommand(opcode, input, output)
		}
		if opcode == 0x750 || opcode == 0x751 || opcode == 0x754 || opcode == 0x755 || opcode == 0x770 {
			return m.portCommand(opcode, input, output)
		}
		if _, ok := flowCommands[opcode]; ok {
			return m.flowCommand(opcode, input, output)
		}
		if _, ok := nicCommands[opcode]; ok {
			return m.nicCommand(opcode, input, output)
		}
		m.resourceFailure(output, 2)
		return nil
	}
	if len(input) < minIn {
		m.resourceFailure(output, 0x50)
		return nil
	}
	if len(output) < minOut {
		m.resourceFailure(output, 0x51)
		return nil
	}
	if opcode == opEnableHCA || opcode == opDisableHCA || opcode == opQueryPages || opcode == opQueryISSI || opcode == opSetISSI || opcode == 0x203 {
		if len(input) != 16 {
			m.resourceFailure(output, 0x50)
			return nil
		}
	}
	if modifier != 0 && opcode != opQueryPages && opcode != opManagePages && opcode != 0x100 && opcode != 0x805 {
		m.resourceFailure(output, 3)
		return nil
	}
	switch opcode {
	case opEnableHCA, opDisableHCA:
		function := binary.BigEndian.Uint16(input[10:12])
		if m.embedded && function == 0 && input[8] == 0 && input[9] == 0 {
			m.hostFunctions.gate = opcode == opEnableHCA
			m.hostFunctions.gateDirty = true
			m.hostFunctionsChanged()
			return nil
		}
		flag := byte(0)
		if m.embedded && function == 0 {
			flag = 0x80
		}
		if input[8] != flag || input[9] != 0 {
			m.resourceFailure(output, 3)
			return nil
		}
		if function != 0 {
			if m.sfFor(function) != nil {
				return m.enableSF(function, opcode == opEnableHCA, output)
			}
			m.setVFEnabled(function, opcode == opEnableHCA, output)
			return nil
		}
		if m.sf != nil && (m.sf.state < sfActive || opcode == opEnableHCA && m.sf.state == sfTeardown) {
			m.resourceFailure(output, 4)
			return nil
		}
		if m.parent != nil && m.sf == nil && !m.parent.vfEnabled[m.function-1] {
			m.resourceFailure(output, 4)
			return nil
		}
		if opcode == opDisableHCA {
			for _, enabled := range m.vfEnabled {
				if enabled {
					m.resourceFailure(output, 6)
					return nil
				}
			}
		}
		if m.enabled == (opcode == opEnableHCA) || opcode == opDisableHCA && m.initialized {
			m.resourceFailure(output, 4)
			return nil
		}
		m.enabled = opcode == opEnableHCA
		m.hostFunctionsChanged()
		if !m.enabled {
			m.issi = 0
			m.resetResources()
		}
		if m.sf != nil {
			state := byte(sfInUse)
			if !m.enabled {
				state = sfActive
				if m.sf.state == sfTeardown {
					state = sfAllocated
				}
			}
			return m.parent.setSFState(m.function, state)
		}
	case opQueryISSI:
		binary.BigEndian.PutUint16(output[10:12], m.issi)
		binary.BigEndian.PutUint32(output[108:112], 2)
	case opSetISSI:
		if binary.BigEndian.Uint16(input[10:12]) != 1 {
			m.resourceFailure(output, 3)
			return nil
		}
		m.issi = 1
	case opManagePages:
		m.managePages(modifier, input, output)
	case opQueryPages:
		if !m.enabled {
			m.resourceFailure(output, 4)
			return nil
		}
		flag := uint32(0)
		if m.embedded {
			flag = 0x80000000
		}
		if modifier < 1 || modifier > 3 || binary.BigEndian.Uint32(input[8:12]) != flag {
			m.resourceFailure(output, 3)
		}
	case 0x100:
		if !m.enabled {
			m.resourceFailure(output, 4)
			return nil
		}
		if modifier>>1 == 0x20 || modifier>>1 == 0x1b {
			m.hwsCapabilityQuery(modifier>>1, input, output)
			return nil
		}
		if input[8] != 0 || binary.BigEndian.Uint16(input[10:12]) != 0 {
			function := binary.BigEndian.Uint16(input[10:12])
			if sf := m.sfFor(function); sf != nil && sf.model != nil && sf.state != sfInvalid && input[8] == 0x80 && input[9] == 0 && modifier>>1 == 0 {
				caps := sf.model.caps
				if modifier&1 == 0 {
					caps = sf.model.maximumCaps()
				}
				copy(output[16:], caps[:])
				return nil
			}
			if !m.embedded || m.hostFunctions == nil || input[8] != 0x80 || input[9] != 0 || binary.BigEndian.Uint16(input[10:12]) > m.hostFunctions.total || modifier>>1 != 0 {
				m.resourceFailure(output, 3)
				return nil
			}
			caps := generalCaps()
			set(caps[:], "cmd_hca_cap", "vhca_id", uint64(binary.BigEndian.Uint16(input[10:12]))+1)
			copy(output[16:], caps[:])
			return nil
		}
		switch modifier >> 1 {
		case 0:
			caps := m.caps
			if modifier&1 == 0 {
				caps = m.maximumCaps()
			}
			copy(output[16:], caps[:])
		case 1:
			for name, value := range map[string]uint64{"csum_cap": 1, "vlan_cap": 1, "max_lso_cap": 11, "rss_ind_tbl_cap": 1} {
				set(output[16:], "per_protocol_networking_offload_caps", name, value)
			}
		case 7:
			properties := section(output[16:], "flow_table_nic_cap", "flow_table_properties_nic_receive")
			for name, value := range map[string]uint64{"ft_support": 1, "flow_modify_en": 1, "modify_root": 1, "identified_miss_table_mode": 1, "flow_table_modify": 1, "reset_root_to_default": 1, "log_max_ft_size": 16, "max_ft_level": 128, "log_max_ft_num": 6, "log_max_destination": 0, "log_max_flow": 12} {
				set(properties, "flow_table_prop_layout", name, value)
			}
			if m.sfSupported {
				set(properties, "flow_table_prop_layout", "log_max_ft_num", m.objectLimitLog(0x930))
			}
			for _, sectionName := range []string{"ft_field_support", "ft_field_bitmask_support"} {
				if m.sfSupported {
					set(section(properties, "flow_table_prop_layout", sectionName), "flow_table_fields_supported", "source_eswitch_port", 1)
					if m.switchID != 0 {
						set(section(properties, "flow_table_prop_layout", sectionName), "flow_table_fields_supported", "metadata_reg_c_0", 1)
					}
				}
				supported := section(properties, "flow_table_prop_layout", sectionName)
				for _, name := range []string{"outer_dmac", "outer_smac", "outer_ether_type", "outer_ip_version", "outer_first_prio", "outer_first_cfi", "outer_first_vid", "outer_sip", "outer_dip", "outer_frag", "outer_ip_protocol", "outer_ip_ecn", "outer_ip_dscp", "outer_udp_sport", "outer_udp_dport", "outer_tcp_sport", "outer_tcp_dport", "outer_tcp_flags"} {
					set(supported, "flow_table_fields_supported", name, 1)
				}
			}
		case 12:
			if !m.sfSupported {
				m.resourceFailure(output, 2)
				break
			}
			// QoS meter allocation: single-object granularity, ranges up to
			// 8192 objects, 8192 objects per function. Other QoS features absent.
			output[16+37] = meterObjectMaxLog
			output[16+38] = meterObjectMaxLog
		case 8, 9:
			m.switchCaps(modifier>>1, output)
		default:
			m.resourceFailure(output, 2)
		}
	case 0x109:
		if !m.enabled || m.initialized {
			m.resourceFailure(output, 4)
			return nil
		}
		proposed := bytes.Clone(input[16:272])
		// Page geometry, the bounded QP profile, and signature-error drain
		// policy are writable. The DOCA Ethernet driver sets drain_sigerr
		// even without RDMA. Retain that policy without enabling QP commands.
		if get(proposed, "cmd_hca_cap", "log_uar_page_sz") > 4 || get(proposed, "cmd_hca_cap", "log_max_qp") > get(m.caps[:], "cmd_hca_cap", "log_max_qp") {
			m.resourceFailure(output, 3)
			return nil
		}
		for _, name := range []string{"log_uar_page_sz", "log_max_qp", "drain_sigerr"} {
			set(proposed, "cmd_hca_cap", name, get(m.caps[:], "cmd_hca_cap", name))
		}
		expected := make([]byte, 4112)
		copy(expected[16:272], m.caps[:])
		m.experimentalHWSGates(0, expected)
		if !bytes.Equal(proposed, expected[16:272]) || !allZero(input[272:]) {
			m.resourceFailure(output, 3)
			return nil
		}
		copy(m.caps[:], input[16:272])
	case 0x102:
		if !m.enabled || m.initialized || m.issi != 1 {
			m.resourceFailure(output, 4)
			return nil
		}
		m.initialized = true
		m.hostFunctionsChanged()
	case 0x103:
		if !m.initialized {
			m.resourceFailure(output, 4)
			return nil
		}
		if binary.BigEndian.Uint16(input[10:12]) != 0 {
			m.resourceFailure(output, 3)
			return nil
		}
		if len(m.eqs) != 0 || len(m.resources) != 0 || len(m.mkeys) != 0 || len(m.cqs) != 0 || len(m.objects) != 0 || len(m.tables) != 0 || len(m.qCounters) != 0 || len(m.meters) != 0 || len(m.flowCounters) != 0 || len(m.modifyHeaders) != 0 || len(m.hwsLeaves) != 0 || len(m.retiredSlots) != 0 {
			m.resourceFailure(output, 6)
			return nil
		}
		m.initialized = false
		m.hostFunctionsChanged()
	case 0x101:
		if !m.initialized {
			m.resourceFailure(output, 4)
			return nil
		}
		// Software model identity, not a claim of a released NVIDIA firmware image.
		copy(output[256:272], "VMCTL_SOFTWARE")
	case 0x805:
		return m.accessRegister(input, output)
	case 0x203: // QUERY_SPECIAL_CONTEXTS
		if !allZero(input[2:6]) || !allZero(input[8:16]) {
			m.resourceFailure(output, 3)
			return nil
		}
		if !m.enabled || !m.initialized {
			m.resourceFailure(output, 4)
			return nil
		}
		// The DOCA Ethernet driver queries these even without RDMA. None
		// of the optional special-memory-key capabilities is advertised:
		// return an empty inventory without allocating keys or DMA access.
	default:
		if !m.initialized {
			m.resourceFailure(output, 4)
			return nil
		}
		switch opcode {
		case 0x301, 0x302, 0x303:
			return m.eqCommand(opcode, input, output)
		default:
			m.resourceCommand(opcode, input, output)
		}
	}
	return nil
}

func allZero(b []byte) bool {
	for _, v := range b {
		if v != 0 {
			return false
		}
	}
	return true
}

func generalCaps() [256]byte {
	var caps [256]byte
	for name, value := range map[string]uint64{
		"hca_cap_2": 1, "port_type": 1, "num_ports": 1, "log_max_eq": 8, "log_max_eq_sz": 15,
		"log_max_pd": 6, "log_max_transport_domain": 6, "log_max_qp": 6,
		"num_of_uars_per_page": 1,
		"eth_net_offloads":     1, "nic_flow_table": 1, "log_max_cq": 6, "log_max_cq_sz": 15,
		"log_max_srq_sz": 1, "log_max_srq": 1, "log_max_mkey": 6, "log_max_mrw_sz": 64, "log_max_rq": 6, "log_max_sq": 6, "log_max_tir": 6, "log_max_tis": 6, "log_max_rqt": 6, "log_max_rqt_size": 7,
		"basic_cyclic_rcv_wqe": 1, "log_max_wq_sz": 10, "log_max_qp_sz": 10,
		"log_min_stride_sz_rq": 4, "log_max_stride_sz_rq": 8, "log_min_stride_sz_sq": 6, "log_max_stride_sz_sq": 6,
		"max_wqe_sz_sq": 1024, "max_wqe_sz_rq": 256, "log_bf_reg_size": 9,
		"log_max_current_uc_list": 6, "log_max_current_mc_list": 6, "log_max_vlan_list": 6,
		"native_port_num": 1,
		"drain_sigerr":    1,
		// The vendor raw-Ethernet verbs profile requires two XRCD handles
		// even with RoCE disabled. Domains do not enable QP transports.
		"xrc": 1, "log_max_xrcd": 6, "log_max_uctx": 6,
		"max_qp_cnt": qCounterLimit,
	} {
		set(caps[:], "cmd_hca_cap", name, value)
	}
	return caps
}

func (m *Model) accessRegister(input, output []byte) error {
	if !m.enabled {
		m.resourceFailure(output, 4)
		return nil
	}
	id := binary.BigEndian.Uint16(input[10:12])
	modifier := binary.BigEndian.Uint16(input[6:8])
	if modifier > 1 || binary.BigEndian.Uint32(input[12:16]) != 0 {
		m.resourceFailure(output, 3)
		return nil
	}
	switch id {
	case 0x5008:
		m.portCounters(modifier == 0, input, output)
		return nil
	case 0x7004:
		if len(input) != 32 || len(output) != 32 || !allZero(input[17:]) || input[16]&0x7f != 0 {
			m.resourceFailure(output, 3)
			return nil
		}
		if modifier == 0 {
			m.hostEndian = input[16]
		}
		output[16] = m.hostEndian
	case 0x6001:
		if len(input) != 80 || len(output) != 80 {
			m.resourceFailure(output, 3)
			return nil
		}
		if modifier == 0 {
			copy(m.nodeDescription[:], input[16:80])
		}
		copy(output[16:80], m.nodeDescription[:])
	default:
		wasUp := m.linkUp()
		m.portRegister(id, modifier == 0, input, output)
		if output[0] == 0 {
			return m.notifyPortChange(wasUp)
		}
	}
	return nil
}

type resourceKey struct {
	kind uint16
	id   uint32
}

func (m *Model) resourceCommand(op uint16, in, out []byte) {
	uid := binary.BigEndian.Uint16(in[2:4])
	if op == 0x80e || op == 0x80f {
		// Only the kernel UID and the 24-bit domain identifier are modeled.
		if len(in) != 16 || !allZero(in[2:8]) || !allZero(in[12:]) || in[8] != 0 || (op == 0x80e && !allZero(in[8:12])) {
			m.resourceFailure(out, 3)
			return
		}
	}
	kind := op &^ 1
	if op&1 != 0 {
		id := binary.BigEndian.Uint32(in[8:12]) & 0xffffff
		key := resourceKey{kind, id}
		if !m.resources[key] || m.resourceOwners[key] != uid {
			m.resourceFailure(out, 5)
			return
		}
		if kind == 0x802 && uid != 0 && uid != sharedSteeringUID {
			delete(m.resources, key)
			delete(m.resourceOwners, key)
			m.retireResource(key, uid, 1, 0)
			return
		}
		if kind == 0x800 {
			if m.rtcReferences(0x800, id) {
				m.resourceFailure(out, 6)
				return
			}
			for _, meter := range m.meters {
				if meter.pd == id {
					m.resourceFailure(out, 6)
					return
				}
			}
			for _, ctx := range m.mkeys {
				if get(ctx, "mkc", "pd") == uint64(id) {
					m.resourceFailure(out, 6)
					return
				}
			}
		}
		for objectKey, obj := range m.objects {
			if (kind == 0x800 && obj.reservedPD == id) || (kind == 0x80e && obj.reservedXRCD == id) {
				m.resourceFailure(out, 6)
				return
			}
			if kind == 0x816 && (objectKey.kind == 0x900 || objectKey.kind == 0x912) {
				layout := "tirc"
				if objectKey.kind == 0x912 {
					layout = "tisc"
				}
				if get(obj.context, layout, "transport_domain") == uint64(id) {
					m.resourceFailure(out, 6)
					return
				}
			}
			if (kind == 0x800 || kind == 0x802) && (objectKey.kind == 0x904 || objectKey.kind == 0x908 || objectKey.kind == 0x500) {
				name := "pd"
				if kind == 0x802 {
					name = "uar_page"
				}
				if get(obj.context[48:], "wq", name) == uint64(id) {
					m.resourceFailure(out, 6)
					return
				}
			}
		}
		if kind == 0x802 {
			for _, cq := range m.cqs {
				if get(cq.context[:], "cqc", "uar_page") == uint64(id) {
					m.resourceFailure(out, 6)
					return
				}
			}
		}
		if kind == 0x802 {
			for _, eq := range m.eqs {
				if eq.uar == id {
					m.resourceFailure(out, 6)
					return
				}
			}
		}
		delete(m.resources, key)
		delete(m.resourceOwners, key)
		return
	}
	limit := uint32(64)
	if kind == 0x802 {
		limit = BARSize >> (12 + get(m.caps[:], "cmd_hca_cap", "log_uar_page_sz"))
	}
	first := uint32(1)
	if kind == 0x802 {
		first = max(1, uint32(8192>>(12+get(m.caps[:], "cmd_hca_cap", "log_uar_page_sz"))))
	}
	for id := first; id < limit; id++ {
		key := resourceKey{kind, id}
		if !m.resources[key] && !m.retiredSlots[key] {
			m.resources[key] = true
			m.resourceOwners[key] = uid
			binary.BigEndian.PutUint32(out[8:12], id)
			return
		}
	}
	m.resourceFailure(out, 0xf)
}

// maxGivenPages bounds the driver pages a function holds, which is 8 MiB of
// addresses; the device itself never requests pages.
const maxGivenPages = 1 << 20

// managePages accepts pages that the driver gives, returns them when it takes
// them back, and acknowledges allocation-failure notices. QUERY_PAGES reports
// no demand, but some drivers still give that count, including an empty
// boot-page give, which real firmware accepts.
func (m *Model) managePages(modifier uint16, input, output []byte) {
	if !m.enabled {
		m.resourceFailure(output, 4)
		return
	}
	flag := uint32(0)
	if m.embedded {
		flag = 0x80000000
	}
	// Pages belong to this function; function_id is zero.
	if binary.BigEndian.Uint32(input[8:12]) != flag {
		m.resourceFailure(output, 3)
		return
	}
	requested := binary.BigEndian.Uint32(input[12:16])
	entries := int(requested)
	switch modifier {
	case 0:
	case 1:
		if len(input)-16 < entries*8 {
			m.resourceFailure(output, 0x50)
			return
		}
		if len(m.givenPages)+entries > maxGivenPages {
			m.resourceFailure(output, 3)
			return
		}
		for i := range entries {
			if binary.BigEndian.Uint64(input[16+8*i:])&0xfff != 0 {
				m.resourceFailure(output, 3)
				return
			}
		}
		for i := range entries {
			m.givenPages = append(m.givenPages, binary.BigEndian.Uint64(input[16+8*i:]))
		}
	case 2:
		if len(output)-16 < entries*8 {
			m.resourceFailure(output, 0x51)
			return
		}
		var taken uint32
		for ; taken < requested && len(m.givenPages) > 0; taken++ {
			last := len(m.givenPages) - 1
			binary.BigEndian.PutUint64(output[16+8*taken:], m.givenPages[last])
			m.givenPages = m.givenPages[:last]
		}
		binary.BigEndian.PutUint32(output[8:12], taken)
	default:
		m.resourceFailure(output, 3)
	}
}
