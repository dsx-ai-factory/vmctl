// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

func TestThirtyTwoVFsHaveIndependentFirmwareResources(t *testing.T) {
	pf, memory := newTestModel(t)
	if err := pf.DeclareVFs(32); err != nil {
		t.Fatal(err)
	}
	pf.enabled, pf.initialized = true, true
	identities := map[uint64]bool{}
	for index := uint16(0); index < 32; index++ {
		command := make([]byte, 16)
		binary.BigEndian.PutUint16(command[10:], index+1)
		if out := firmware(t, pf, 0x104, command, 12); out[0] != 0 {
			t.Fatalf("enable VF %d: %x", index, out)
		}
		vf, err := pf.NewVF(index, memory)
		if err != nil {
			t.Fatal(err)
		}
		defer vf.Close()
		vf.enabled, vf.initialized = true, true
		id := get(vf.caps[:], "cmd_hca_cap", "vhca_id")
		if identities[id] {
			t.Fatalf("VF %d aliases identity %d", index, id)
		}
		identities[id] = true
		if out := firmware(t, vf, 0x800, make([]byte, 16), 16); out[0] != 0 || out[11] != 1 {
			t.Fatalf("VF %d independent PD namespace: %x", index, out)
		}
	}
}

func TestVFRequiresPFEnablementAndCannotManageSibling(t *testing.T) {
	pf, memory := newTestModel(t)
	if err := pf.DeclareVFs(2); err != nil {
		t.Fatal(err)
	}
	if _, err := pf.NewVF(0, memory); err == nil {
		t.Fatal("attached disabled VF")
	}
	pf.enabled, pf.initialized = true, true
	command := make([]byte, 16)
	binary.BigEndian.PutUint16(command[10:], 1)
	if out := firmware(t, pf, 0x104, command, 12); out[0] != 0 {
		t.Fatalf("enable VF: %x", out)
	}
	vf, err := pf.NewVF(0, memory)
	if err != nil {
		t.Fatal(err)
	}
	defer vf.Close()
	if _, err := pf.NewVF(0, memory); err == nil {
		t.Fatal("duplicate VF")
	}
	if out := firmware(t, vf, 0x104, command, 12); out[0] != 3 {
		t.Fatal("VF managed another function")
	}
	if out := firmware(t, vf, 0x104, make([]byte, 16), 12); out[0] != 0 {
		t.Fatalf("VF enable self: %x", out)
	}
	vf.enabled, vf.initialized = true, true
	for _, m := range []*Model{pf, vf} {
		out := firmware(t, m, 0x800, make([]byte, 16), 16)
		if out[0] != 0 || out[11] != 1 {
			t.Fatalf("independent PD namespace: %x", out)
		}
	}
	if get(pf.caps[:], "cmd_hca_cap", "vhca_id") == get(vf.caps[:], "cmd_hca_cap", "vhca_id") {
		t.Fatal("function identity aliases PF")
	}
	if out := firmware(t, pf, 0x105, command, 12); out[0] != 6 {
		t.Fatal("disabled live VF")
	}
	vf.Close()
	if out := firmware(t, pf, 0x105, command, 12); out[0] != 0 {
		t.Fatalf("disable closed VF: %x", out)
	}
	if !pf.resources[resourceKey{0x800, 1}] {
		t.Fatal("VF teardown destroyed PF resources")
	}
	if out := firmware(t, pf, 0x104, command, 12); out[0] != 0 {
		t.Fatalf("re-enable VF: %x", out)
	}
	replacement, err := pf.NewVF(0, memory)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	vf.Close()
	if pf.vfs[0] != replacement {
		t.Fatal("duplicate close detached replacement VF")
	}
	if len(replacement.resources) != 0 || replacement.enabled {
		t.Fatal("VF recreation retained queues or HCA state")
	}
}

func TestSRIOVModelConfigurationDiagnostics(t *testing.T) {
	for _, count := range []uint16{0, 33, 65535} {
		m, _ := newTestModel(t)
		if err := m.DeclareVFs(count); err == nil || err.Error() != "mlx5 PF requires one declaration of 1 through 32 VFs before initialization" {
			t.Fatalf("VF capacity: %v", err)
		}
	}
	m, memory := newTestModel(t)
	if _, err := m.NewVF(0, memory); err == nil || err.Error() != "mlx5 VF must be enabled by its PF and not already attached" {
		t.Fatalf("VF attachment: %v", err)
	}
}
