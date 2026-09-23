// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import "testing"

func TestJumboMTURegistersAndVportBounds(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	in, out := make([]byte, 32), make([]byte, 32)
	set(in[16:], "pmtu_reg", "local_port", 1)
	m.portRegister(0x5003, false, in, out)
	if out[0] != 0 || get(out[16:], "pmtu_reg", "max_mtu") != 9216+22 || get(out[16:], "pmtu_reg", "oper_mtu") != 1500+22 {
		t.Fatalf("MTU capability/default: %x", out)
	}
	for _, mtu := range []uint64{1550 + 22, 9216 + 22, 9216 + 23, 63} {
		set(in[16:], "pmtu_reg", "admin_mtu", mtu)
		clear(out)
		m.portRegister(0x5003, true, in, out)
		valid := mtu >= 64 && mtu <= 9216+22
		if (out[0] == 0) != valid {
			t.Fatalf("physical MTU %d: %x", mtu, out)
		}
		vport := make([]byte, 512)
		set(vport[12:16], "modify_nic_vport_field_select", "mtu", 1)
		set(vport[256:], "nic_vport_context", "mtu", mtu)
		result := firmware(t, m, 0x755, vport, 16)
		if (result[0] == 0) != valid {
			t.Fatalf("vport MTU %d: %x", mtu, result)
		}
	}
	if m.port.mtu != 9216+22 || get(m.port.context[:], "nic_vport_context", "mtu") != 9216+22 {
		t.Fatal("invalid MTU changed configured state")
	}
}
