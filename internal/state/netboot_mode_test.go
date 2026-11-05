// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package state

import (
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
)

func TestNetbootModePersistsAndCanBeCleared(t *testing.T) {
	dir := t.TempDir()
	store := MustNew(dir)
	if err := store.Add(t.Context(), domain.Machine{ID: "dpu", Name: "dpu", State: domain.MachineStopped, NetbootMode: domain.NetbootModeHTTP}); err != nil {
		t.Fatal(err)
	}
	closeTestResource(t, store)
	store = MustNew(dir)
	t.Cleanup(func() { closeTestResource(t, store) })
	m, err := store.Resolve(t.Context(), "dpu")
	if err != nil {
		t.Fatal(err)
	}
	if m.NetbootMode != domain.NetbootModeHTTP {
		t.Fatalf("netboot mode = %q after reopen", m.NetbootMode)
	}
	if _, err := store.Update(t.Context(), m.ID, func(m *domain.Machine) error { m.NetbootMode = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	m, err = store.Resolve(t.Context(), "dpu")
	if err != nil {
		t.Fatal(err)
	}
	if m.NetbootMode != "" {
		t.Fatalf("netboot mode = %q, want cleared", m.NetbootMode)
	}
}

func TestNetbootModeMigrationLeavesExistingMachinesUnset(t *testing.T) {
	dir := t.TempDir()
	db := openStoreAtMigrationVersion(t, dir, 51)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO machines (`+machineColumns+`) VALUES (
 ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"dpu", "dpu", "", nil, "", "", "aarch64", "", "", "", "", "", "", "/firmware/edk2.fd", 2, 512, 0, 0, 42, "vm", "stopped", "2026-11-04T00:00:00Z", "", "", 8); err != nil {
		t.Fatal(err)
	}
	closeTestResource(t, db)
	store := MustNew(dir)
	t.Cleanup(func() { closeTestResource(t, store) })
	m, err := store.Resolve(t.Context(), "dpu")
	if err != nil {
		t.Fatal(err)
	}
	if m.NetbootMode != "" {
		t.Fatalf("migration set netboot mode %q on an existing machine", m.NetbootMode)
	}
}
