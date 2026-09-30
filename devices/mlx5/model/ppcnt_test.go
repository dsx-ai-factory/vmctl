// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"encoding/binary"
	"testing"
)

// Regression for the stock 7.0 kernel switchdev crash's remaining cause,
// after fixing Q counters: mlx5_ib's representor bind reads PPCNT
// (register 0x5008) through ACCESS_REG, which fell through to the
// unimplemented default and returned BAD_OP, failing the IB representor
// probe with -ENOMEM.
func TestPPCNTAlwaysPresentGroupsReadZero(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	in, out := make([]byte, 16+256), make([]byte, 16+256)
	set(in[16:], "ppcnt_reg", "local_port", 1)
	for _, grp := range []uint64{0, 1, 2} {
		set(in[16:], "ppcnt_reg", "grp", grp)
		clear(out)
		m.portRegister(0x5008, false, in, out)
		if out[0] != 0 {
			t.Fatalf("group %d: status %x", grp, out[0])
		}
		if get(out[16:], "ppcnt_reg", "local_port") != 1 {
			t.Fatalf("group %d: local_port not echoed: %x", grp, out)
		}
		for i, b := range out[16+8:] { // counter_set: always zero.
			if b != 0 {
				t.Fatalf("group %d: counter_set byte %d not zero: %x", grp, i, b)
			}
		}
	}
}

func TestPPCNTRejectsUnadvertisedGroupsAndWrites(t *testing.T) {
	m, _ := newTestModel(t)
	m.initialized = true
	in, out := make([]byte, 16+256), make([]byte, 16+256)
	set(in[16:], "ppcnt_reg", "local_port", 1)
	set(in[16:], "ppcnt_reg", "grp", 8) // Physical layer counters: not advertised.
	m.portRegister(0x5008, false, in, out)
	if out[0] != 3 {
		t.Fatalf("unadvertised group: status %x, want 3", out[0])
	}
	clear(out)
	set(in[16:], "ppcnt_reg", "grp", 0)
	m.portRegister(0x5008, true, in, out)
	if out[0] != 3 {
		t.Fatalf("write: status %x, want 3", out[0])
	}
}

// Reproduces the exact stock-driver command sequence via the general
// dispatch path (opcode 0x805, ACCESS_REG), not the portRegister helper
// directly.
func TestPPCNTViaAccessRegisterDispatch(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled, m.initialized = true, true
	in := make([]byte, 16+256)
	binary.BigEndian.PutUint16(in[6:8], 1) // op_mod: query (read).
	binary.BigEndian.PutUint16(in[10:12], 0x5008)
	set(in[16:], "ppcnt_reg", "local_port", 1)
	out := firmware(t, m, 0x805, in, 16+256)
	if out[0] != 0 {
		t.Fatalf("ACCESS_REG PPCNT query: status %x", out[0])
	}
}
