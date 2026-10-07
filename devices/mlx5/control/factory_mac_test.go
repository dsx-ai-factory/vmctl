// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"errors"
	"github.com/nvidia-dev/vmctl/devices/mlx5/internal/testfs"
	"io/fs"
	"testing"
)

func TestConfiguredFactoryMACPersistsAndFlintReportsIt(t *testing.T) {
	fs := testfs.New(t)
	mac, err := ParseFactoryMAC("02:00:00:01:00:02")
	if err != nil {
		t.Fatal(err)
	}
	if err := InitializeMAC(t.Context(), fs, ZeroTrust, mac); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		s, err := Open(t.Context(), fs)
		if err != nil {
			t.Fatal(err)
		}
		c, err := s.Configuration(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if c.MAC(0) != mac || c.MAC(255) != ([6]byte{2, 0, 0, 1, 1, 1}) {
			t.Fatalf("MAC range: %x %x", c.MAC(0), c.MAC(255))
		}
		for _, role := range []Role{Host, DPU} {
			for _, factory := range []bool{false, true} {
				data, status, err := s.NVConfig(t.Context(), role, NVBaseMACGUID, false, factory, make([]byte, 64))
				if err != nil || status != 0 || !bytes.Equal(data[2:8], mac[:]) {
					t.Fatalf("Flint identity: %x %d %v", data, status, err)
				}
			}
		}
		if _, err := s.Activate(t.Context(), 17); err != nil {
			t.Fatal(err)
		}
		if _, err := s.ResetNVConfig(t.Context(), DPU); err != nil {
			t.Fatal(err)
		}
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
	}
	if err := InitializeMAC(t.Context(), fs, ZeroTrust, [6]byte{2, 0, 0, 2, 0, 2}); err == nil {
		t.Fatal("existing identity overwritten")
	}
}
func TestFactoryMACValidation(t *testing.T) {
	for _, value := range []string{"", "garbage", "00:00:00:00:00:00", "01:00:00:00:00:00", "ff:ff:ff:ff:ff:ff", "02:ff:ff:ff:ff:02", "02:00:00:00:00:00:00:01"} {
		if _, err := ParseFactoryMAC(value); err == nil {
			t.Fatalf("accepted %q", value)
		}
	}
	for _, value := range []string{"02:00:00:01:00:02", "00:11:22:33:44:55", "fe:ff:ff:ff:ff:00"} {
		if _, err := ParseFactoryMAC(value); err != nil {
			t.Fatalf("rejected %q: %v", value, err)
		}
	}
}

func TestFactoryMACUpdatePreservesIdentityAndPersistsBeforePublication(t *testing.T) {
	s, path := openTestStore(t, ZeroTrust)
	original, err := s.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	mac := [6]byte{2, 0, 0, 1, 0, 2}
	if err := s.ConfigureFactoryMAC(t.Context(), mac); err != nil {
		t.Fatal(err)
	}
	changed, err := s.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if changed.Serial != original.Serial || changed.DeviceID != original.DeviceID || changed.Generation != original.Generation+1 || changed.MAC(0) != mac {
		t.Fatalf("unexpected configuration: %+v", changed)
	}
	if err := s.ConfigureFactoryMAC(t.Context(), mac); err != nil {
		t.Fatal(err)
	}
	again, err := s.Configuration(t.Context())
	if err != nil || again != changed {
		t.Fatalf("identical update changed identity: %v", err)
	}
	fault := &faultFilesystem{FileSystem: path, at: "rename"}
	s.filesystem = fault
	if err := s.ConfigureFactoryMAC(t.Context(), [6]byte{2, 0, 0, 2, 0, 2}); !errors.Is(err, errPersistence) {
		t.Fatalf("persistence error lost: %v", err)
	}
	if _, err := s.Configuration(t.Context()); !errors.Is(err, errPersistence) {
		t.Fatal("published an unpersisted configuration")
	}
	s.filesystem = path
	reopened, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	}()
	restored, err := reopened.Configuration(t.Context())
	if err != nil || restored != changed {
		t.Fatalf("failed update changed durable identity: %+v %v", restored, err)
	}
}

func TestGeneratedFactoryMACKeepsLegacyStateShape(t *testing.T) {
	s, path := openTestStore(t, ZeroTrust)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	data, err := fs.ReadFile(path, StateFile)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(data, []byte("base_mac")) {
		t.Fatal("unconfigured device rewrote legacy identity schema")
	}
}

func TestFactoryMACDiagnostics(t *testing.T) {
	for _, tc := range []struct{ value, want string }{
		{"invalid", "mlx5 factory MAC is invalid\n  hint: set parameters.mac to a six-byte unicast MAC"},
		{"01:00:00:00:00:01", "mlx5 factory MAC is invalid\n  hint: set parameters.mac to a nonzero six-byte unicast MAC with space for 256 consecutive addresses"},
	} {
		if _, err := ParseFactoryMAC(tc.value); err == nil || err.Error() != tc.want {
			t.Fatalf("diagnostic: %v", err)
		}
	}
	s, _ := openTestStore(t, ZeroTrust)
	s.state.Generation = 1<<63 - 1
	if err := s.ConfigureFactoryMAC(t.Context(), [6]byte{2, 0, 0, 1, 0, 2}); err == nil || err.Error() != "Device configuration generation is exhausted" {
		t.Fatalf("generation: %v", err)
	}
}
