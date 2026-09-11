// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"reflect"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
)

func TestMediaBootRecordsSurviveStoreReopen(t *testing.T) {
	dir := t.TempDir()
	store := MustNew(dir)
	selection := domain.MediaBootSelection{MediaID: "installer", SHA256: strings.Repeat("a", 64), BMCID: "bmc"}
	machine := domain.Machine{ID: "target", Name: "target", State: domain.MachineStopped,
		PendingMediaBoot: &selection, Restart: &domain.MachineRestart{MediaBoot: &selection},
		MediaBootAttempt: &domain.MediaBootAttempt{Selection: selection, Generation: "previous", State: domain.MediaBootStarted}}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = MustNew(dir)
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	saved, err := store.Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(saved.PendingMediaBoot, machine.PendingMediaBoot) ||
		!reflect.DeepEqual(saved.Restart.MediaBoot, machine.Restart.MediaBoot) ||
		!reflect.DeepEqual(saved.MediaBootAttempt, machine.MediaBootAttempt) {
		t.Fatalf("round trip = %#v", saved)
	}
	if _, err := store.Update(t.Context(), machine.ID, func(m *domain.Machine) error {
		m.Restart, m.PendingMediaBoot, m.MediaBootAttempt = nil, nil, nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	saved, err = store.Resolve(t.Context(), machine.ID)
	if err != nil || saved.Restart != nil || saved.PendingMediaBoot != nil || saved.MediaBootAttempt != nil {
		t.Fatalf("cleared = %#v, %v", saved, err)
	}
}

func TestMediaBootMigrationPreservesLegacyNetworkIntent(t *testing.T) {
	dir := t.TempDir()
	db := openStoreAtMigrationVersion(t, dir, 34)
	// Version 34 has the same machine row as version 35, but no media boot
	// child table. Populate actual legacy rows before opening the new store.
	for _, id := range []string{"pending", "reserved"} {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO machines (`+machineColumns+`) VALUES (
            ?, ?, '', NULL, '', '', 'x86_64', '', '', '', '', '', '', '', 2, 1024,
            0, 1, ?, 0, '', 'stopped', '2026-09-11T00:00:00Z', '', '', 8)`, id, id, boolInt(id == "pending")); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO machine_restarts (machine_id, force, accelerator, boot_once_network)
        VALUES ('reserved', 1, 'kvm', 1)`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	store := MustNew(dir)
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	machines, err := store.List(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, machine := range machines {
		if !machine.BootOnceNetwork || machine.PendingMediaBoot != nil || machine.MediaBootAttempt != nil {
			t.Fatalf("migration changed policy: %#v", machine)
		}
		if machine.ID == "pending" && !machine.PendingBootOnceNetwork {
			t.Fatal("pending network lost")
		}
		if machine.ID == "reserved" && (machine.Restart == nil || !machine.Restart.BootOnceNetwork || machine.Restart.MediaBoot != nil || machine.PendingBootOnceNetwork) {
			t.Fatal("reserved network changed")
		}
	}
}

func TestMediaBootRejectsCorruptOrConflictingState(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*domain.Machine)
	}{
		{"digest", func(m *domain.Machine) { m.PendingMediaBoot.SHA256 = "invalid" }},
		{"pending conflict", func(m *domain.Machine) { m.PendingBootOnceNetwork = true }},
		{"reserved conflict", func(m *domain.Machine) {
			m.Restart = &domain.MachineRestart{BootOnceNetwork: true, MediaBoot: m.PendingMediaBoot}
			m.PendingMediaBoot = nil
		}},
		{"attempt state", func(m *domain.Machine) {
			m.MediaBootAttempt = &domain.MediaBootAttempt{Selection: *m.PendingMediaBoot, Generation: "g", State: "retry"}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			machine := domain.Machine{ID: "target", Name: "target", PendingMediaBoot: &domain.MediaBootSelection{MediaID: "installer", BMCID: "bmc", SHA256: strings.Repeat("a", 64)}}
			tc.mutate(&machine)
			if err := validateMachineMediaBoot(machine); err == nil {
				t.Fatal("corrupt state accepted")
			}
		})
	}
}

func TestMediaBootIntentIsNotInheritedByClone(t *testing.T) {
	store := MustNew(t.TempDir())
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	selection := domain.MediaBootSelection{MediaID: "installer", BMCID: "bmc", SHA256: strings.Repeat("a", 64)}
	machine := domain.Machine{ID: "original", Name: "original", State: domain.MachineStopped,
		PendingMediaBoot: &selection, MediaBootAttempt: &domain.MediaBootAttempt{Selection: selection, Generation: "old", State: domain.MediaBootStarted}}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	cloned, err := store.Clone(t.Context(), machine.ID, domain.Machine{ID: "clone", Name: "clone"})
	if err != nil {
		t.Fatal(err)
	}
	if cloned.PendingMediaBoot != nil || cloned.MediaBootAttempt != nil || cloned.Restart != nil {
		t.Fatalf("clone inherited BMC boot intent: %#v", cloned)
	}
}
