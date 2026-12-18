// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package state

import (
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/identifier"
)

func TestStackRegistrationLifecycle(t *testing.T) {
	store := MustNew(t.TempDir())
	created := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	registration := domain.StackRegistration{
		Name: "demo", Source: "/work/first.yaml", SourceDigest: "first-digest",
		MachineOrder: []string{"database", "api"}, CreatedAt: created, UpdatedAt: created,
	}
	if err := store.UpsertStackRegistration(t.Context(), registration); err != nil {
		t.Fatal(err)
	}

	updated := created.Add(time.Hour)
	registration.Source = "/work/moved.yaml"
	registration.SourceDigest = "second-digest"
	registration.MachineOrder = []string{"database", "worker", "api"}
	registration.CreatedAt = updated
	registration.UpdatedAt = updated
	if err := store.UpsertStackRegistration(t.Context(), registration); err != nil {
		t.Fatal(err)
	}

	got, err := store.StackRegistration(t.Context(), "demo")
	if err != nil {
		t.Fatal(err)
	}
	if got.Name != registration.Name || got.Source != registration.Source || got.SourceDigest != registration.SourceDigest ||
		!reflect.DeepEqual(got.MachineOrder, registration.MachineOrder) || !got.CreatedAt.Equal(created) || !got.UpdatedAt.Equal(updated) {
		t.Fatalf("stack registration = %#v", got)
	}
	listed, err := store.ListStackRegistrations(t.Context())
	if err != nil || len(listed) != 1 || listed[0].Name != "demo" {
		t.Fatalf("stack registrations = %#v, %v", listed, err)
	}

	if err := store.RemoveStackRegistration(t.Context(), "demo"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.StackRegistration(t.Context(), "demo"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("removed stack registration error = %v", err)
	}
	if err := store.RemoveStackRegistration(t.Context(), "demo"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("repeated stack registration removal error = %v", err)
	}
}

func TestStackRegistrationRejectsCorruptMachineOrder(t *testing.T) {
	store := MustNew(t.TempDir())
	now := time.Date(2026, 9, 1, 10, 0, 0, 0, time.UTC)
	if err := store.UpsertStackRegistration(t.Context(), domain.StackRegistration{
		Name: "demo", MachineOrder: []string{"node"}, CreatedAt: now, UpdatedAt: now,
	}); err != nil {
		t.Fatal(err)
	}
	db, err := store.database(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`UPDATE stack_registrations SET machine_order_json = '["node","node"]' WHERE name = 'demo'`); err != nil {
		t.Fatal(err)
	}
	_, err = store.ListStackRegistrations(t.Context())
	if err == nil || !strings.Contains(err.Error(), "saved state is invalid") {
		t.Fatalf("corrupt stack registration error = %v", err)
	}
}

func TestStackVMMBuildIDTracksStackWithoutChangingRunningRuntime(t *testing.T) {
	dir := t.TempDir()
	store := MustNew(dir)
	t.Cleanup(func() { closeTestResource(t, store) })
	runtime := &domain.QEMURuntime{BuildID: strings.Repeat("a", 64), Directory: "/existing", Version: "11.1.0"}
	machine := domain.Machine{ID: "node", Name: "node", Stack: "lab", State: domain.MachineRunning,
		Runtime: &domain.Runtime{Generation: "generation", Phase: domain.RuntimeRunning, QEMU: runtime}}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	initialGeneration := powerGeneration(t, store, machine.ID)
	if err := store.UpsertStackRegistration(t.Context(), domain.StackRegistration{Name: "other", VMMBuildID: strings.Repeat("d", 64)}); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{strings.Repeat("b", 64), strings.Repeat("c", 64), ""} {
		if err := store.UpsertStackRegistration(t.Context(), domain.StackRegistration{Name: machine.Stack, VMMBuildID: id}); err != nil {
			t.Fatal(err)
		}
		closeTestResource(t, store)
		store = MustNew(dir)
		reg, err := store.StackRegistration(t.Context(), machine.Stack)
		if err != nil || reg.VMMBuildID != id {
			t.Fatalf("saved pin = %q, want %q, error = %v", reg.VMMBuildID, id, err)
		}
		got, err := store.Resolve(t.Context(), machine.ID)
		if err != nil {
			t.Fatal(err)
		}
		if got.StackVMMBuildID != id || got.PowerGeneration != initialGeneration || got.State != domain.MachineRunning || got.Runtime == nil ||
			!reflect.DeepEqual(got.Runtime.QEMU, runtime) || !reflect.DeepEqual(got.QEMU, runtime) {
			t.Fatalf("unexpected launch pin or runtime after setting pin %q: %+v", id, got)
		}
	}
}

func TestStackVMMBuildIDInvalidRegistration(t *testing.T) {
	store := MustNew(t.TempDir())
	t.Cleanup(func() { closeTestResource(t, store) })
	reg := domain.StackRegistration{Name: "lab", VMMBuildID: strings.Repeat("a", 64)}
	if err := store.UpsertStackRegistration(t.Context(), reg); err != nil {
		t.Fatal(err)
	}
	bad := reg
	bad.VMMBuildID = strings.Repeat("B", 64)
	const problem = "\n  stack: lab\n  problem: VMM build ID must contain exactly 64 lowercase hexadecimal characters"
	want := "stack VMM build ID is invalid" + problem + "\n  hint: provide the full lowercase build ID or omit the pin"
	if err := store.UpsertStackRegistration(t.Context(), bad); !diagnostic.IsCode(err, diagnostic.CodeInvalidInput) || err.Error() != want {
		t.Fatalf("invalid VMM pin error = %v, want %s", err, want)
	}
	got, err := store.StackRegistration(t.Context(), reg.Name)
	if err != nil || got.VMMBuildID != reg.VMMBuildID {
		t.Fatalf("invalid update changed the prior pin: %+v, %v", got, err)
	}
	if err := store.Add(t.Context(), domain.Machine{ID: "node", Name: "node", State: domain.MachineStopped, Stack: reg.Name}); err != nil {
		t.Fatal(err)
	}
	db, err := store.database(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `UPDATE stack_registrations SET vmm_build_id = '' WHERE name = 'lab'`); err != nil {
		t.Fatal(err)
	}
	want = "saved stack VMM build ID is invalid" + problem + "\n  hint: restore the state database from a valid backup"
	_, regErr := store.StackRegistration(t.Context(), reg.Name)
	_, machineErr := store.Resolve(t.Context(), "node")
	for _, err := range []error{regErr, machineErr} {
		if !errors.Is(err, errInvalidStateRow) || !diagnostic.IsCode(err, diagnostic.CodeCorrupt) || err.Error() != want {
			t.Fatalf("corrupt VMM pin error = %v, want %s", err, want)
		}
	}
}

func TestStackVMMBuildIDMigration(t *testing.T) {
	for _, test := range []struct {
		name string
		pin  string
		ipmi bool
	}{
		{name: "released IPMI schema 75", ipmi: true},
		{name: "VMM preview schema 75", pin: strings.Repeat("a", 64)},
	} {
		t.Run(test.name, func(t *testing.T) {
			dir := t.TempDir()
			db := openStoreAtMigrationVersion(t, dir, 75)
			execMediaSQL(t, db, `INSERT INTO stack_registrations
(name, source_path, source_digest, machine_order_json, created_at, updated_at)
VALUES ('lab', 'lab.yaml', 'digest', '["node"]', '2026-11-04T00:00:00Z', '2026-11-04T00:00:00Z')`)
			insertPreBoardMachine(t, db, domain.Machine{ID: "node", Name: "node", State: domain.MachineStopped})
			execMediaSQL(t, db, `UPDATE machines SET stack = 'lab', power_generation = 7 WHERE id = 'node'`)
			if test.ipmi {
				execMediaSQL(t, db, `INSERT INTO machine_ipmi (machine_id) VALUES ('node')`)
			} else {
				// Reproduce preview version 75 with its original Goose history.
				execMediaSQL(t, db, `DROP TABLE machine_ipmi`)
				execMediaSQL(t, db, `ALTER TABLE stack_registrations ADD COLUMN vmm_build_id TEXT`)
				execMediaSQL(t, db, `UPDATE stack_registrations SET vmm_build_id = ? WHERE name = 'lab'`, test.pin)
			}
			closeTestResource(t, db)
			store := MustNew(dir)
			t.Cleanup(func() { closeTestResource(t, store) })
			reg, err := store.StackRegistration(t.Context(), "lab")
			if err != nil || reg.VMMBuildID != test.pin || reg.SourceDigest != "digest" || !reflect.DeepEqual(reg.MachineOrder, []string{"node"}) {
				t.Fatalf("upgraded stack = %+v, error = %v", reg, err)
			}
			machine, err := store.Resolve(t.Context(), "node")
			if err != nil || machine.Stack != "lab" || machine.StackVMMBuildID != test.pin || machine.IPMI != test.ipmi || machine.PowerGeneration != 7 {
				t.Fatalf("upgraded machine = %+v, error = %v", machine, err)
			}
		})
	}
}
