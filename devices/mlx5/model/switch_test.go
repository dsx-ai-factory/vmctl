// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

func TestSwitchManagerIdentity(t *testing.T) {
	m, _ := newTestModel(t)
	const guid = 0x0200000012345678
	m.SetSwitchManager(guid)
	for _, stage := range []string{"initial", "reset"} {
		t.Run(stage, func(t *testing.T) {
			if out := firmware(t, m, opEnableHCA, make([]byte, 16), 12); out[0] != 0 {
				t.Fatalf("enable HCA: %x", out)
			}
			for _, mode := range []uint16{0, 1} {
				in := make([]byte, 16)
				binary.BigEndian.PutUint16(in[6:], mode)
				out := firmware(t, m, 0x100, in, 4112)
				if out[0] != 0 || get(out[16:], "cmd_hca_cap", "eswitch_manager") != 1 {
					t.Fatalf("capability mode %d lacks switch-manager identity: status %x", mode, out[0])
				}
				// The manager identity must not claim accelerated forwarding.
				for _, group := range []uint16{8, 9} {
					binary.BigEndian.PutUint16(in[6:], group<<1|mode)
					out = firmware(t, m, 0x100, in, 4112)
					if out[0] != 0 || !allZero(out[16:]) {
						t.Fatalf("group %d mode %d must report no offloads: %x", group, mode, out[:32])
					}
				}
			}
			m.SetSwitchManager(guid + 1) // Identity is immutable while enabled.
			m.issi = 1
			if out := firmware(t, m, 0x102, make([]byte, 32), 16); out[0] != 0 {
				t.Fatalf("initialize HCA: %x", out)
			}
			out := firmware(t, m, 0x754, make([]byte, 16), 272)
			if out[0] != 0 || get(out[16:], "nic_vport_context", "system_image_guid") != guid {
				t.Fatalf("NIC vport did not report the persisted switch GUID: %x", out)
			}
		})
		m.Reset()
	}
}

func TestSwitchManagerUnavailableToHostAndVFs(t *testing.T) {
	pf, memory := newTestModel(t)
	if err := pf.DeclareVFs(1); err != nil {
		t.Fatal(err)
	}
	pf.enabled, pf.initialized = true, true
	pf.vfEnabled[0] = true
	vf, err := pf.NewVF(0, memory)
	if err != nil {
		t.Fatal(err)
	}
	defer vf.Close()
	vf.SetSwitchManager(0x0200000012345678)
	vf.enabled = true
	for _, m := range []*Model{pf, vf} {
		for _, mode := range []uint16{0, 1} {
			in := make([]byte, 16)
			binary.BigEndian.PutUint16(in[6:], mode)
			out := firmware(t, m, 0x100, in, 4112)
			if out[0] != 0 || get(out[16:], "cmd_hca_cap", "eswitch_manager") != 0 {
				t.Fatal("ordinary PF or VF acquired switch management")
			}
			for _, group := range []uint16{8, 9} {
				binary.BigEndian.PutUint16(in[6:], group<<1|mode)
				if out := firmware(t, m, 0x100, in, 4112); out[0] != 2 {
					t.Fatalf("ordinary PF or VF accepted switch capability group %d: %x", group, out[0])
				}
			}
		}
	}
}
