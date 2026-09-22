// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"encoding/binary"
	"testing"
)

func TestSavedEffectiveConfigurationAndResetReplay(t *testing.T) {
	s, path := openTestStore(t, ZeroTrust)
	write := func(enabled bool, count uint32) {
		t.Helper()
		data := make([]byte, 12)
		binary.BigEndian.PutUint32(data, 1<<31)
		if enabled {
			count |= 1 << 31
		}
		binary.BigEndian.PutUint32(data[4:], count)
		if _, status, err := s.NVConfig(t.Context(), DPU, NVGlobalPCI, true, false, data); err != nil || status != 0 {
			t.Fatalf("write: %d %v", status, err)
		}
	}
	initial, err := s.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	write(true, 1)
	saved, err := s.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if saved.Generation != initial.Generation+1 || saved.Saved.VFs != 1 || saved.Effective.VFs != 2 {
		t.Fatalf("saved update: %+v", saved)
	}
	active, err := s.Activate(t.Context(), 42)
	if err != nil {
		t.Fatal(err)
	}
	if active.Effective.VFs != 1 || active.Generation != saved.Generation+1 {
		t.Fatalf("activation: %+v", active)
	}
	write(false, 2)
	next, err := s.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	}()
	replay, err := reopened.Activate(t.Context(), 42)
	if err != nil {
		t.Fatal(err)
	}
	if replay != next {
		t.Fatalf("reset retry activated a later write: %+v != %+v", replay, next)
	}
	disabled, err := reopened.Activate(t.Context(), 43)
	if err != nil {
		t.Fatal(err)
	}
	if disabled.Effective.Functions() != 0 || disabled.Saved.SRIOV || disabled.Generation != next.Generation+1 {
		t.Fatalf("disable: %+v", disabled)
	}
	s = reopened
	write(true, 2)
	pending, err := reopened.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	stale, err := reopened.Activate(t.Context(), 42)
	if err != nil {
		t.Fatal(err)
	}
	if stale != pending || stale.Effective.Functions() != 0 {
		t.Fatal("an older reset replay activated later settings")
	}
	restored, err := reopened.Activate(t.Context(), 44)
	if err != nil {
		t.Fatal(err)
	}
	if restored.Effective.Functions() != 2 {
		t.Fatal("fresh reset did not apply settings")
	}

}

func TestDeviceIdentityIsUniqueAndPersistent(t *testing.T) {
	first, filesystem := openTestStore(t, ZeroTrust)
	second, _ := openTestStore(t, ZeroTrust)
	a, err := first.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	b, err := second.Configuration(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if a.DeviceID == 0 || a.DeviceID == b.DeviceID || !ValidSerial(a.Serial) || !ValidSerial(b.Serial) || a.Serial == b.Serial {
		t.Fatalf("device identity collision: %v %v", a, b)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(t.Context(), filesystem)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := reopened.Close(); err != nil {
			t.Error(err)
		}
	}()
	after, err := reopened.Activate(t.Context(), 77)
	if err != nil {
		t.Fatal(err)
	}
	if after.DeviceID != a.DeviceID || after.Serial != a.Serial {
		t.Fatal("reset changed device identity")
	}
	seen := map[[6]byte]bool{}
	for _, c := range []Configuration{a, b} {
		for _, fn := range []byte{0, 1, 2, 16, 255} {
			mac := c.MAC(fn)
			if mac[0] != 2 || seen[mac] {
				t.Fatalf("invalid/duplicate MAC: %x", mac)
			}
			seen[mac] = true
		}
	}
}
