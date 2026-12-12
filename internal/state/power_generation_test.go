// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package state

import (
	"errors"
	"sort"
	"sync"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
)

func powerGeneration(t *testing.T, store *Store, id string) int64 {
	t.Helper()
	machine, err := store.MachineByID(t.Context(), id)
	if err != nil {
		t.Fatal(err)
	}
	return machine.PowerGeneration
}

func testRuntime(generation string, phase domain.RuntimePhase) *domain.Runtime {
	return &domain.Runtime{Generation: generation, Phase: phase, Accelerator: "tcg", PIDFile: "/run/" + generation + ".pid"}
}

func TestPowerGenerationCountsEachPowerStep(t *testing.T) {
	steps := []struct {
		name   string
		update func(*domain.Machine) error
		counts bool
	}{
		{"prepare a runtime before launch", func(m *domain.Machine) error {
			m.Runtime = testRuntime("first", domain.RuntimePrepared)
			return nil
		}, true},
		{"mark the runtime launching", func(m *domain.Machine) error {
			m.Runtime.Phase = domain.RuntimeLaunching
			return nil
		}, true},
		{"commit execution", func(m *domain.Machine) error {
			m.Runtime.Phase, m.State = domain.RuntimeRunning, domain.MachineRunning
			return nil
		}, true},
		{"save the process identity", func(m *domain.Machine) error {
			m.Runtime.PID, m.Runtime.ProcessStartTime, m.Runtime.HostBootID = 42, 7, "boot"
			return nil
		}, false},
		{"pause", func(m *domain.Machine) error { m.State = domain.MachineFrozen; return nil }, false},
		{"resume", func(m *domain.Machine) error { m.State = domain.MachineRunning; return nil }, false},
		{"change a setting", func(m *domain.Machine) error { m.SSHUser = "other"; return nil }, false},
		{"rewrite the unchanged machine", func(*domain.Machine) error { return nil }, false},
		{"mark the runtime cleaning before stop", func(m *domain.Machine) error {
			m.Runtime.Phase = domain.RuntimeCleaning
			return nil
		}, true},
		{"commit the stop", func(m *domain.Machine) error {
			m.Runtime, m.State = nil, domain.MachineStopped
			return nil
		}, true},
		{"rewrite the stopped machine", func(*domain.Machine) error { return nil }, false},
		{"prepare the next runtime", func(m *domain.Machine) error {
			m.Runtime = testRuntime("second", domain.RuntimePrepared)
			return nil
		}, true},
		{"replace a runtime in one write", func(m *domain.Machine) error {
			m.Runtime = testRuntime("third", domain.RuntimePrepared)
			return nil
		}, true},
		{"clean up a failed launch", func(m *domain.Machine) error { m.Runtime = nil; return nil }, true},
		{"reject an update", func(*domain.Machine) error { return errors.New("refused") }, false},
	}
	store := MustNew(t.TempDir())
	t.Cleanup(func() { closeTestResource(t, store) })
	if err := store.Add(t.Context(), domain.Machine{ID: "target", Name: "target", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	previous := powerGeneration(t, store, "target")
	if previous != 0 {
		t.Fatalf("new stopped machine power generation = %d, want 0", previous)
	}
	for _, step := range steps {
		t.Run(step.name, func(t *testing.T) {
			saved, err := store.Update(t.Context(), "target", step.update)
			current := powerGeneration(t, store, "target")
			if step.counts != (current > previous) {
				t.Fatalf("power generation went from %d to %d, counted=%v want %v", previous, current, current > previous, step.counts)
			}
			if err == nil && saved.PowerGeneration != current {
				t.Fatalf("update returned power generation %d, saved %d", saved.PowerGeneration, current)
			}
			previous = current
		})
	}
}

func TestPowerGenerationReturnedByRegistrationAndCloneMatchesStoredCount(t *testing.T) {
	store := MustNew(t.TempDir())
	t.Cleanup(func() { closeTestResource(t, store) })

	stopped, err := store.RegisterMachine(t.Context(), domain.Machine{ID: "stopped", Name: "stopped", State: domain.MachineStopped})
	if err != nil {
		t.Fatal(err)
	}
	if saved := powerGeneration(t, store, "stopped"); stopped.PowerGeneration != 0 || saved != 0 {
		t.Fatalf("stopped registration returned %d, saved %d, want 0", stopped.PowerGeneration, saved)
	}

	prepared, err := store.RegisterMachine(t.Context(), domain.Machine{ID: "prepared", Name: "prepared", State: domain.MachineStopped, Runtime: testRuntime("first", domain.RuntimePrepared)})
	if err != nil {
		t.Fatal(err)
	}
	if saved := powerGeneration(t, store, "prepared"); prepared.PowerGeneration != 1 || saved != 1 {
		t.Fatalf("registration with a runtime returned %d, saved %d, want 1", prepared.PowerGeneration, saved)
	}

	// Give the source a history, then stop it so it can be cloned.
	if _, err := store.Update(t.Context(), "prepared", func(m *domain.Machine) error { m.Runtime = nil; return nil }); err != nil {
		t.Fatal(err)
	}
	source := powerGeneration(t, store, "prepared")
	if source < 2 {
		t.Fatalf("source power generation = %d, want at least 2", source)
	}
	clone, err := store.CloneIf(t.Context(), "prepared", domain.Machine{ID: "clone", Name: "clone"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if saved := powerGeneration(t, store, "clone"); clone.PowerGeneration != 0 || saved != 0 {
		t.Fatalf("clone returned %d, saved %d, want 0", clone.PowerGeneration, saved)
	}
	if after := powerGeneration(t, store, "prepared"); after != source {
		t.Fatalf("cloning changed the source's power generation from %d to %d", source, after)
	}
}

func TestPowerGenerationCountsRuntimeReconciliation(t *testing.T) {
	store := MustNew(t.TempDir())
	t.Cleanup(func() { closeTestResource(t, store) })
	runtime := testRuntime("observed", domain.RuntimeRunning)
	runtime.PID, runtime.ProcessStartTime, runtime.HostBootID = 42, 7, "boot"
	for _, machine := range []domain.Machine{
		{ID: "exited", Name: "exited", State: domain.MachineRunning, Runtime: runtime},
		{ID: "other", Name: "other", State: domain.MachineStopped},
	} {
		if err := store.Add(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
	}
	before, other := powerGeneration(t, store, "exited"), powerGeneration(t, store, "other")
	// A guest that powered itself off is counted when its exit is committed.
	snapshot := RuntimeSnapshot{Generation: "observed", Phase: domain.RuntimeRunning, PIDFile: runtime.PIDFile, PID: 42, ProcessStartTime: 7, HostBootID: "boot"}
	reconciled, err := store.ReconcileRuntimes(t.Context(), map[string]RuntimeSnapshot{"exited": snapshot})
	if err != nil || len(reconciled) != 1 {
		t.Fatalf("reconciled = %v, %v", reconciled, err)
	}
	after := powerGeneration(t, store, "exited")
	if after <= before {
		t.Fatalf("observed exit left power generation at %d (was %d)", after, before)
	}
	if got := powerGeneration(t, store, "other"); got != other {
		t.Fatalf("another machine's power generation changed from %d to %d", other, got)
	}
	// A stale observation changes nothing and is not counted.
	if reconciled, err := store.ReconcileRuntimes(t.Context(), map[string]RuntimeSnapshot{"exited": snapshot}); err != nil || len(reconciled) != 0 {
		t.Fatalf("stale reconciliation = %v, %v", reconciled, err)
	}
	if got := powerGeneration(t, store, "exited"); got != after {
		t.Fatalf("stale observation moved power generation from %d to %d", after, got)
	}
}

func TestPowerGenerationSurvivesReopen(t *testing.T) {
	dir := t.TempDir()
	store := MustNew(dir)
	if err := store.Add(t.Context(), domain.Machine{ID: "target", Name: "target", State: domain.MachineRunning, Runtime: testRuntime("first", domain.RuntimeRunning)}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(t.Context(), "target", func(m *domain.Machine) error {
		m.Runtime.Phase = domain.RuntimeCleaning
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	want := powerGeneration(t, store, "target")
	closeTestResource(t, store)
	store = MustNew(dir)
	t.Cleanup(func() { closeTestResource(t, store) })
	if got := powerGeneration(t, store, "target"); got != want || want != 2 {
		t.Fatalf("power generation after reopen = %d, want %d (2)", got, want)
	}
}

func TestPowerGenerationIsStrictlyIncreasingUnderConcurrentWrites(t *testing.T) {
	store := MustNew(t.TempDir())
	t.Cleanup(func() { closeTestResource(t, store) })
	if err := store.Add(t.Context(), domain.Machine{ID: "target", Name: "target", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	const writers, rounds = 8, 5
	results := make(chan int64, writers*rounds)
	var wg sync.WaitGroup
	for range writers {
		wg.Go(func() {
			for range rounds {
				saved, err := store.Update(t.Context(), "target", func(m *domain.Machine) error {
					if m.Runtime == nil {
						m.Runtime = testRuntime("launch", domain.RuntimePrepared)
					} else {
						m.Runtime = nil
					}
					return nil
				})
				if err != nil {
					t.Error(err)
					return
				}
				results <- saved.PowerGeneration
			}
		})
	}
	wg.Wait()
	close(results)
	var seen []int64
	for generation := range results {
		seen = append(seen, generation)
	}
	sort.Slice(seen, func(i, j int) bool { return seen[i] < seen[j] })
	if len(seen) != writers*rounds {
		t.Fatalf("recorded %d power steps, want %d", len(seen), writers*rounds)
	}
	// Every committed step observed its own distinct value: 1, 2, 3, ...
	for index, generation := range seen {
		if generation != int64(index+1) {
			t.Fatalf("power generations = %v, want a gapless increasing sequence", seen)
		}
	}
	if got := powerGeneration(t, store, "target"); got != writers*rounds {
		t.Fatalf("final power generation = %d, want %d", got, writers*rounds)
	}
}

func TestPowerGenerationMigrationUpgradesExistingState(t *testing.T) {
	dir := t.TempDir()
	db := openStoreAtMigrationVersion(t, dir, 73)
	for _, statement := range []string{
		`INSERT INTO machines
(id,name,image,backing_image_hash,disk_path,arch,machine_type,cpu_model,
smbios_manufacturer,smbios_product,smbios_serial,nic_model,firmware,cpus,
memory_mib,allow_egress,boot_once_network,vsock_cid,ssh_user,state,created_at,
stack,config_drive_path,desired_state)
VALUES ('running','running','','','','aarch64','','','','','','','',
4,8192,0,0,0,'vm','running','2026-11-04T00:00:00Z','','','running'),
('stopped','stopped','','','','aarch64','','','','','','','',
4,8192,0,0,0,'vm','stopped','2026-11-04T00:00:00Z','','','stopped')`,
		`INSERT INTO machine_runtimes (machine_id,generation,phase,pid_file,qmp_path,log_path,boot_id,guest_agent_path,serial_path,namespace_pid)
VALUES ('running','before-upgrade','running','/run/pid','/run/qmp','/run/log','','','',0)`,
	} {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	closeTestResource(t, db)
	store := MustNew(dir)
	t.Cleanup(func() { closeTestResource(t, store) })
	for _, id := range []string{"running", "stopped"} {
		if got := powerGeneration(t, store, id); got != 0 {
			t.Fatalf("upgraded machine %s power generation = %d, want 0", id, got)
		}
	}
	if backups := migrationBackups(t, dir, 73, latestSchemaVersion); len(backups) != 1 {
		t.Fatalf("migration backups=%v", backups)
	}
	running, err := store.MachineByID(t.Context(), "running")
	if err != nil {
		t.Fatal(err)
	}
	if running.Runtime == nil || running.Runtime.Generation != "before-upgrade" || running.State != domain.MachineRunning {
		t.Fatalf("upgrade changed the running machine: %+v", running)
	}
	// The first transition after the upgrade is counted.
	stopped, err := store.Update(t.Context(), "running", func(m *domain.Machine) error {
		m.Runtime, m.State = nil, domain.MachineStopped
		return nil
	})
	if err != nil || stopped.PowerGeneration != 1 {
		t.Fatalf("stop after upgrade = generation %d, %v; want 1", stopped.PowerGeneration, err)
	}
}
