// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package management

import (
	"encoding/binary"
	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/testfs"
	"testing"
)

// MFT uses MGIR, not HCA num_ports, to enumerate LINK_TYPE_P1/P2.
func TestMGIRAdvertisesBothPhysicalPorts(t *testing.T) {
	path := testfs.New(t)
	if err := control.Initialize(t.Context(), path, control.ZeroTrust); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	data := make([]byte, 160)
	status, err := access(t.Context(), store, control.DPU, 0x9020, false, data)
	if err != nil {
		t.Fatal(err)
	}
	if status != 0 || (binary.BigEndian.Uint32(data[4:])>>16)&0xfff != 2 {
		t.Fatalf("MGIR status=%d hardware=%x", status, data[:16])
	}
}

func TestManagementRegistersShareFactoryMAC(t *testing.T) {
	path := testfs.New(t)
	if err := control.Initialize(t.Context(), path, control.ZeroTrust); err != nil {
		t.Fatal(err)
	}
	store, err := control.Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	configuration, err := store.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	mac := configuration.MAC(0)
	for _, role := range []control.Role{control.Host, control.DPU} {
		mgir := make([]byte, 160)
		status, err := access(t.Context(), store, role, 0x9020, false, mgir)
		if err != nil {
			t.Fatal(err)
		}
		if status != 0 || string(mgir[18:24]) != string(mac[:]) {
			t.Fatalf("MGIR: status %d MAC %x, want %x", status, mgir[18:24], mac)
		}
		for _, mode := range []uint32{0, 2} {
			nv := make([]byte, 76)
			binary.BigEndian.PutUint32(nv, 64|mode<<22)
			binary.BigEndian.PutUint32(nv[4:], control.NVBaseMACGUID)
			status, err := access(t.Context(), store, role, 0x9024, false, nv)
			if err != nil {
				t.Fatal(err)
			}
			if status != 0 || binary.BigEndian.Uint32(nv)&0x1ff != 16 || string(nv[14:20]) != string(mac[:]) {
				t.Fatalf("MNVDA: status %d payload %x", status, nv)
			}
		}
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := access(t.Context(), store, control.DPU, 0x9020, false, make([]byte, 160)); err == nil {
		t.Fatal("unavailable identity store returned a successful MGIR response")
	}
}
