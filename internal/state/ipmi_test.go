// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package state

import (
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
)

func TestIPMISettingPersistsAndCanBeCleared(t *testing.T) {
	dir := t.TempDir()
	store := MustNew(dir)
	if err := store.Add(t.Context(), domain.Machine{ID: "node", Name: "node", State: domain.MachineStopped, IPMI: true}); err != nil {
		t.Fatal(err)
	}
	closeTestResource(t, store)
	store = MustNew(dir)
	t.Cleanup(func() { closeTestResource(t, store) })
	m, err := store.Resolve(t.Context(), "node")
	if err != nil {
		t.Fatal(err)
	}
	if !m.IPMI {
		t.Fatal("IPMI setting lost after reopen")
	}
	if _, err := store.Update(t.Context(), m.ID, func(m *domain.Machine) error { m.IPMI = false; return nil }); err != nil {
		t.Fatal(err)
	}
	m, err = store.Resolve(t.Context(), "node")
	if err != nil {
		t.Fatal(err)
	}
	if m.IPMI {
		t.Fatal("IPMI setting not cleared")
	}
}

func TestIPMIMigrationLeavesExistingMachinesWithoutIPMI(t *testing.T) {
	dir := t.TempDir()
	db := openStoreAtMigrationVersion(t, dir, 73)
	if err := insertMachineRow(t.Context(), db, domain.Machine{ID: "host", Name: "host", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	closeTestResource(t, db)
	store := MustNew(dir)
	t.Cleanup(func() { closeTestResource(t, store) })
	m, err := store.Resolve(t.Context(), "host")
	if err != nil {
		t.Fatal(err)
	}
	if m.IPMI {
		t.Fatal("migration attached IPMI to an existing machine")
	}
}
