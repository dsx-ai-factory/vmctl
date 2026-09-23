// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

func TestSixteenVFsHaveIndependentFunctionAndResourceIdentities(t *testing.T) {
	pf, memory := newTestModel(t)
	if err := pf.DeclareVFs(16); err != nil {
		t.Fatal(err)
	}
	pf.enabled, pf.initialized = true, true
	identities := map[uint64]bool{get(pf.caps[:], "cmd_hca_cap", "vhca_id"): true}
	for index := uint16(0); index < 16; index++ {
		command := make([]byte, 16)
		binary.BigEndian.PutUint16(command[10:], index+1)
		if out := firmware(t, pf, 0x104, command, 12); out[0] != 0 {
			t.Fatalf("enable VF %d: %x", index, out)
		}
		vf, err := pf.NewVF(index, memory)
		if err != nil {
			t.Fatalf("attach VF %d: %v", index, err)
		}
		t.Cleanup(vf.Close)
		identity := get(vf.caps[:], "cmd_hca_cap", "vhca_id")
		if identities[identity] {
			t.Fatalf("VF %d aliases function identity %d", index, identity)
		}
		identities[identity] = true
		vf.enabled, vf.initialized = true, true
		out := firmware(t, vf, 0x800, make([]byte, 16), 16)
		if out[0] != 0 || out[11] != 1 {
			t.Fatalf("VF %d independent PD allocation: %x", index, out)
		}
	}
	if _, err := pf.NewVF(16, memory); err == nil {
		t.Fatal("attached a VF beyond the declared capacity")
	}
	last := uint16(15)
	pf.vfs[last].Close()
	if !pf.vfs[0].resources[resourceKey{0x800, 1}] {
		t.Fatal("last VF teardown changed the first VF")
	}
}
