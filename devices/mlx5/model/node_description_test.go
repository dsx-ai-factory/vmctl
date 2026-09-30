// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"bytes"
	"encoding/binary"
	"testing"
)

// Regression for the last cause of the stock 7.0 kernel switchdev crash,
// after fixing Q counters and PPCNT: mlx5_ib unconditionally reads NODE_DESC
// (register 0x6001) during RDMA device init, independent of any capability
// bit. It fell through to the unimplemented default and returned BAD_OP,
// failing the IB representor probe with -ENOMEM.
func TestNodeDescriptionQueryDefaultsToZero(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled, m.initialized = true, true
	in := make([]byte, 80)
	binary.BigEndian.PutUint16(in[6:8], 1) // op_mod: query (read).
	binary.BigEndian.PutUint16(in[10:12], 0x6001)
	out := firmware(t, m, 0x805, in, 80)
	if out[0] != 0 {
		t.Fatalf("ACCESS_REG NODE_DESC query: status %x", out[0])
	}
	if !bytes.Equal(out[16:80], make([]byte, 64)) {
		t.Fatalf("unset node description not zero: %x", out[16:80])
	}
}

func TestNodeDescriptionSetPersistsAcrossQueries(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled, m.initialized = true, true
	description := bytes.Repeat([]byte("x"), 64)

	set := make([]byte, 80)
	binary.BigEndian.PutUint16(set[10:12], 0x6001)
	copy(set[16:80], description) // op_mod: 0 (write).
	if out := firmware(t, m, 0x805, set, 80); out[0] != 0 {
		t.Fatalf("ACCESS_REG NODE_DESC set: status %x", out[0])
	}

	query := make([]byte, 80)
	binary.BigEndian.PutUint16(query[6:8], 1)
	binary.BigEndian.PutUint16(query[10:12], 0x6001)
	out := firmware(t, m, 0x805, query, 80)
	if out[0] != 0 || !bytes.Equal(out[16:80], description) {
		t.Fatalf("node description not persisted: %x", out)
	}
}

func TestNodeDescriptionRejectsMalformedSize(t *testing.T) {
	m, _ := newTestModel(t)
	m.enabled, m.initialized = true, true
	in := make([]byte, 79) // One byte short of the fixed 64-byte payload.
	binary.BigEndian.PutUint16(in[10:12], 0x6001)
	out := firmware(t, m, 0x805, in, 79)
	if out[0] != 3 {
		t.Fatalf("undersized NODE_DESC command: status %x, want 3", out[0])
	}
}
