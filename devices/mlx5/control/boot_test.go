// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/binary"
	"sync"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/testfs"
)

func bootParameters(t *testing.T, values map[string]string) BootParameters {
	t.Helper()
	p, err := ParseBootParameters(func(name string) (string, bool) { v, ok := values[name]; return v, ok })
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestBootParameterValidation(t *testing.T) {
	p := bootParameters(t, nil)
	if p.PCI != (PCISettings{SRIOV: true, VFs: 2}) || p.Mode != ZeroTrust {
		t.Fatalf("defaults: %+v", p)
	}
	for _, pair := range [][2]string{{"num_vfs", "33"}, {"num_vfs", "-1"}, {"sriov_enabled", "1"}, {"privilege_mode", "trusted"}} {
		_, err := ParseBootParameters(func(name string) (string, bool) { return pair[1], name == pair[0] })
		if err == nil {
			t.Fatalf("accepted %v", pair)
		}
	}
	_, err := ParseBootParameters(func(name string) (string, bool) { return "33", name == "num_vfs" })
	want := "mlx5 boot parameter is invalid\n  parameter: num_vfs\n  actual value: 33\n  expected value: an integer from 0 through 32\n  hint: set devices.<name>.parameters.num_vfs to an integer from 0 through 32"
	if err.Error() != want {
		t.Fatalf("diagnostic:\n%s", err)
	}
}

func TestBootConcurrentIdentityAndParameterOwnership(t *testing.T) {
	files := testfs.New(t)
	p := bootParameters(t, map[string]string{"num_vfs": "32", "privilege_mode": "trusted-host"})
	results := make(chan Configuration, 8)
	var workers sync.WaitGroup
	for range 8 {
		workers.Go(func() {
			c, err := LoadBootConfiguration(t.Context(), files, p)
			if err != nil {
				t.Error(err)
				return
			}
			results <- c
		})
	}
	workers.Wait()
	close(results)
	var first Configuration
	for c := range results {
		if first.DeviceID == 0 {
			first = c
		}
		if c != first {
			t.Fatalf("inconsistent identity: %+v versus %+v", c, first)
		}
	}
	if first.DeviceID == 0 || first.Effective != p.PCI || first.Saved != p.PCI || first.Mode != p.Mode {
		t.Fatalf("boot: %+v", first)
	}
	s, err := Open(t.Context(), files)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, factory := range []bool{false, true} {
		data, status, err := s.NVConfig(t.Context(), DPU, NVGlobalPCI, false, factory, make([]byte, 12))
		if err != nil || status != 0 || binary.BigEndian.Uint32(data[4:]) != 0x80000020 {
			t.Fatalf("query: %x %d %v", data, status, err)
		}
	}
	data := make([]byte, 12)
	binary.BigEndian.PutUint32(data, 1<<31)
	binary.BigEndian.PutUint32(data[4:], 0x80000002)
	if _, status, err := s.NVConfig(t.Context(), DPU, NVGlobalPCI, true, false, data); err != nil || status != NVWriteDenied {
		t.Fatalf("contradictory PCI write: %d %v", status, err)
	}
	r, err := s.Handle(t.Context(), DPU, Request{Operation: SetMode, ID: 1, Mode: ZeroTrust, Generation: first.Generation})
	if err != nil || r.Status != Denied {
		t.Fatalf("contradictory mode write: %+v %v", r, err)
	}
	if status, err := s.ResetNVConfig(t.Context(), DPU); err != nil || status != 0 {
		t.Fatalf("reset: %d %v", status, err)
	}
	after, err := s.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if after.Saved != p.PCI || after.Effective != p.PCI || after.Mode != p.Mode || after.Serial != first.Serial {
		t.Fatalf("reset changed parameters: %+v", after)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	p = bootParameters(t, map[string]string{"sriov_enabled": "false"})
	after, err = LoadBootConfiguration(t.Context(), files, p)
	if err != nil {
		t.Fatal(err)
	}
	if after.Effective != p.PCI || after.Mode != ZeroTrust || after.Serial != first.Serial || after.BaseMAC != first.BaseMAC {
		t.Fatalf("parameter update: %+v", after)
	}
}

func TestBootRequiresExplicitLegacyMigration(t *testing.T) {
	s, files := openTestStore(t, ZeroTrust)
	data := make([]byte, 12)
	binary.BigEndian.PutUint32(data, 1<<31)
	binary.BigEndian.PutUint32(data[4:], 0x80000020)
	if _, status, err := s.NVConfig(t.Context(), DPU, NVGlobalPCI, true, false, data); err != nil || status != 0 {
		t.Fatalf("seed: %d %v", status, err)
	}
	old, err := s.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	_, err = LoadBootConfiguration(t.Context(), files, bootParameters(t, nil))
	want := "mlx5 saved settings require explicit parameter migration\n  parameter: num_vfs\n  saved value: 32\n  default value: 2\n  hint: set devices.<name>.parameters.num_vfs to \"32\" to preserve the saved setting"
	if err == nil || err.Error() != want {
		t.Fatalf("migration diagnostic: %v", err)
	}
	c, err := LoadBootConfiguration(t.Context(), files, bootParameters(t, map[string]string{"num_vfs": "32"}))
	if err != nil {
		t.Fatal(err)
	}
	if c.Effective.VFs != 32 || c.Serial != old.Serial || c.BaseMAC != old.BaseMAC {
		t.Fatalf("migration: %+v", c)
	}
}

func TestBootMACAndFactoryPrivilege(t *testing.T) {
	files := testfs.New(t)
	p := bootParameters(t, map[string]string{"mac": "02:00:00:01:00:02"})
	c, err := LoadBootConfiguration(t.Context(), files, p)
	if err != nil {
		t.Fatal(err)
	}
	p = bootParameters(t, nil)
	kept, err := LoadBootConfiguration(t.Context(), files, p)
	if err != nil {
		t.Fatal(err)
	}
	if kept.BaseMAC != c.BaseMAC || kept.Serial != c.Serial {
		t.Fatalf("removal changed identity: %+v", kept)
	}
	s, err := Open(t.Context(), files)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	}()
	for _, factory := range []bool{false, true} {
		data, status, err := s.NVConfig(t.Context(), DPU, NVHostPrivilege, false, factory, make([]byte, 4))
		if err != nil || status != 0 || binary.BigEndian.Uint32(data) != hostPrivilegeLimited {
			t.Fatalf("privilege query: %x %d %v", data, status, err)
		}
	}
	data := make([]byte, 4)
	if _, status, err := s.NVConfig(t.Context(), DPU, NVHostPrivilege, true, false, data); err != nil || status != NVWriteDenied {
		t.Fatalf("contradictory privilege: %d %v", status, err)
	}
	binary.BigEndian.PutUint32(data, hostPrivilegeLimited)
	if _, status, err := s.NVConfig(t.Context(), DPU, NVHostPrivilege, true, false, data); err != nil || status != 0 {
		t.Fatalf("idempotent privilege: %d %v", status, err)
	}
	corrupt := s.copyState()
	corrupt.Effective.VFs = 32
	if err := validateState(corrupt); err == nil {
		t.Fatal("accepted contradictory stored/effective parameters")
	}
}
