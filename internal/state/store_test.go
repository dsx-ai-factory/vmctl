package state

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
)

func TestStoreLifecycleAndPersistence(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	machine := domain.Machine{ID: "bb000000-0000-4000-8000-000000000000", Name: "node", State: domain.MachineStopped, CreatedAt: time.Now()}
	if err := store.Add(machine); err != nil {
		t.Fatal(err)
	}
	got, err := New(dir).Resolve("b")
	if err != nil || got.Name != "node" {
		t.Fatalf("Resolve(b) = %#v, %v", got, err)
	}
	removed, err := store.Remove("node")
	if err != nil || removed.ID != machine.ID {
		t.Fatalf("Remove(node) = %#v, %v", removed, err)
	}
	if machines, err := store.List(); err != nil || len(machines) != 0 {
		t.Fatalf("List() = %#v, %v", machines, err)
	}
}

func TestImageRemovalAndPruning(t *testing.T) {
	store := New(t.TempDir())
	now := time.Now()
	images := []domain.Image{
		{ID: "aa000000-0000-4000-8000-000000000000", Tag: "used", DiskPath: "/images/used.qcow2", CreatedAt: now},
		{ID: "bb000000-0000-4000-8000-000000000000", Tag: "unused", DiskPath: "/images/unused.qcow2", CreatedAt: now.Add(time.Second)},
		{ID: "cc000000-0000-4000-8000-000000000000", Tag: "delete-me", DiskPath: "/images/delete.qcow2", CreatedAt: now.Add(2 * time.Second)},
	}
	for _, image := range images {
		if err := store.AddImage(image); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Add(domain.Machine{ID: "machine-id", Name: "node", Image: "used", State: domain.MachineStopped, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	removed, err := store.RemoveImage("cc")
	if err != nil || removed.Tag != "delete-me" {
		t.Fatalf("RemoveImage(cc) = %#v, %v", removed, err)
	}
	pruned, err := store.PruneImages()
	if err != nil {
		t.Fatal(err)
	}
	if len(pruned) != 1 || pruned[0].Tag != "unused" {
		t.Fatalf("PruneImages() = %#v, want unused image", pruned)
	}
	remaining, err := store.ListImages()
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 1 || remaining[0].Tag != "used" {
		t.Fatalf("ListImages() = %#v, want used image", remaining)
	}
}

func TestRemoveImageReportsAmbiguousPrefix(t *testing.T) {
	store := New(t.TempDir())
	for _, image := range []domain.Image{
		{ID: "aa000000-0000-4000-8000-000000000000", Tag: "one"},
		{ID: "ab000000-0000-4000-8000-000000000000", Tag: "two"},
	} {
		if err := store.AddImage(image); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.RemoveImage("a"); err == nil {
		t.Fatal("RemoveImage(a) succeeded, want ambiguous error")
	} else {
		var ambiguous *identifier.AmbiguousError
		if !errors.As(err, &ambiguous) {
			t.Fatalf("RemoveImage(a) error = %T %v", err, err)
		}
	}
}

func TestFreshStoreCreatesSecureSQLiteState(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	if machines, err := store.List(); err != nil || len(machines) != 0 {
		t.Fatalf("List() = %#v, %v", machines, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{databaseName, lockName} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0o077 != 0 {
			t.Fatalf("%s mode = %o, want owner-only", name, info.Mode().Perm())
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "state.json")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("state.json stat error = %v, want not exist", err)
	}
}

func TestDatabasePragmas(t *testing.T) {
	store := New(t.TempDir())
	db, err := store.database()
	if err != nil {
		t.Fatal(err)
	}
	var journalMode string
	if err := db.QueryRow(`PRAGMA journal_mode`).Scan(&journalMode); err != nil {
		t.Fatal(err)
	}
	if journalMode != "wal" {
		t.Fatalf("journal_mode = %q, want wal", journalMode)
	}
	for name, want := range map[string]int{
		"busy_timeout": 5000,
		"foreign_keys": 1,
		"synchronous":  2,
	} {
		var got int
		if err := db.QueryRow(`PRAGMA ` + name).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Fatalf("%s = %d, want %d", name, got, want)
		}
	}
}

func TestSQLiteRoundTripsAllNestedState(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 8, 13, 12, 34, 56, 789, time.UTC)
	exitCode := 7
	registration := &domain.ProbeRegistration{Version: 1, Readiness: &domain.ProbeSpec{
		Provider: "ssh", User: "vm", Command: []string{"true"}, Timeout: domain.ProbeDuration(time.Second), Attempts: 2,
	}}
	override := &domain.ProbeOverride{Version: 1, HealthDisabled: true}
	wantMachine := domain.Machine{
		ID: "machine-id", Name: "node", Image: "demo/base", DiskPath: "/disk", Arch: "x86_64",
		Profile: "smart", MachineType: "q35", CPUModel: "host", NICModel: "virtio-net-pci",
		Firmware: "/firmware", CPUs: 4, MemoryMiB: 2048,
		NICs:        []domain.MachineNIC{{NetworkID: "network-id", NetworkName: "lab", MAC: "02:00:00:00:00:01", IP: "10.0.0.2/24"}},
		AllowEgress: true, BootOnceNetwork: true, VsockCID: 42, SSHUser: "vm",
		ImageProbes: registration, ProbeOverride: override, Probes: registration,
		ReadinessObservation: &domain.ProbeObservation{Kind: "readiness", Status: domain.ProbeHealthy, ObservedAt: now, BootID: "boot", ExitCode: &exitCode, Detail: "ready\nnow"},
		HealthObservation:    &domain.ProbeObservation{Kind: "health", Status: domain.ProbeUnhealthy, ObservedAt: now, BootID: "boot", Detail: "not ready"},
		State:                domain.MachineRunning,
		Runtime:              &domain.Runtime{PIDFile: "/pid", QMPPath: "/qmp", LogPath: "/log", NICs: []domain.RuntimeNIC{{NetworkID: "network-id", Tap: "tap0"}}, BootID: "boot", GuestAgentPath: "/ga", SerialPath: "/serial", NamespacePID: 123},
		CreatedAt:            now, Stack: "demo",
	}
	wantNetwork := domain.Network{ID: "network-id", Name: "lab", Bridge: "vmbr0", MTU: 9000, CreatedAt: now, Stack: "demo"}
	wantImage := domain.Image{ID: "image-id", Tag: "demo/base", DiskPath: "/base", Format: "qcow2", Arch: "x86_64", CPUs: 2, MemoryMiB: 1024, BootOnceNetwork: true, SSHUser: "vm", Probes: registration, CreatedAt: now}
	store := New(dir)
	if err := store.AddNetwork(wantNetwork); err != nil {
		t.Fatal(err)
	}
	if err := store.AddImage(wantImage); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(wantMachine); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	store = New(dir)
	gotMachine, err := store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	gotNetwork, err := store.ResolveNetwork("lab")
	if err != nil {
		t.Fatal(err)
	}
	gotImage, err := store.ResolveImage("demo/base")
	if err != nil {
		t.Fatal(err)
	}
	assertJSONEqual(t, gotMachine, wantMachine)
	assertJSONEqual(t, gotNetwork, wantNetwork)
	assertJSONEqual(t, gotImage, wantImage)
}

func TestStoreRejectsFutureDatabaseSchema(t *testing.T) {
	dir := t.TempDir()
	store := New(dir)
	if _, err := store.List(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	db, err := openDatabase(filepath.Join(dir, databaseName))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO schema_migrations (version, applied_at) VALUES (?, ?)`, schemaVersion+1, formatTime(time.Now())); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := New(dir).List(); err == nil {
		t.Fatal("List() accepted a future database schema")
	}
}

func TestMachineConstraintsRetainSentinelErrors(t *testing.T) {
	store := New(t.TempDir())
	first := domain.Machine{ID: "one", Name: "one", Network: "lab", MAC: "02:00:00:00:00:01", VsockCID: 42, State: domain.MachineStopped}
	if err := store.Add(first); err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name    string
		machine domain.Machine
		want    error
	}{
		{name: "name", machine: domain.Machine{ID: "two", Name: "one"}, want: ErrNameExists},
		{name: "cid", machine: domain.Machine{ID: "two", Name: "two", VsockCID: 42}, want: ErrCIDExists},
		{name: "mac", machine: domain.Machine{ID: "two", Name: "two", Network: "lab", MAC: first.MAC}, want: ErrMACExists},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := store.Add(test.machine); !errors.Is(err, test.want) {
				t.Fatalf("Add() error = %v, want %v", err, test.want)
			}
		})
	}
}

func TestConcurrentStoresSerializeDuplicateMachineNames(t *testing.T) {
	dir := t.TempDir()
	const count = 8
	errorsByWriter := make(chan error, count)
	var ready sync.WaitGroup
	ready.Add(count)
	start := make(chan struct{})
	for index := 0; index < count; index++ {
		go func(index int) {
			ready.Done()
			<-start
			store := New(dir)
			defer store.Close()
			errorsByWriter <- store.Add(domain.Machine{ID: string(rune('a' + index)), Name: "node", State: domain.MachineStopped})
		}(index)
	}
	ready.Wait()
	close(start)
	var succeeded, duplicates int
	for index := 0; index < count; index++ {
		err := <-errorsByWriter
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrNameExists):
			duplicates++
		default:
			t.Fatalf("concurrent Add error = %v", err)
		}
	}
	if succeeded != 1 || duplicates != count-1 {
		t.Fatalf("succeeded = %d, duplicates = %d", succeeded, duplicates)
	}
}

func assertJSONEqual(t *testing.T, got, want any) {
	t.Helper()
	gotJSON, err := json.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	if string(gotJSON) != string(wantJSON) {
		t.Fatalf("round trip mismatch:\n got %s\nwant %s", gotJSON, wantJSON)
	}
}

func TestLoadInvalidatesObservationFromPriorBoot(t *testing.T) {
	store := New(t.TempDir())
	observation := &domain.ProbeObservation{Kind: "health", Status: domain.ProbeHealthy, BootID: "old"}
	machine := domain.Machine{ID: "id", Name: "node", State: domain.MachineRunning, Runtime: &domain.Runtime{BootID: "new"}, HealthObservation: observation}
	if err := store.Add(machine); err != nil {
		t.Fatal(err)
	}
	loaded, err := store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	if loaded.HealthObservation != nil {
		t.Fatalf("stale observation survived: %#v", loaded.HealthObservation)
	}
}

func TestStoreRejectsDuplicateNames(t *testing.T) {
	store := New(t.TempDir())
	if err := store.Add(domain.Machine{ID: "1", Name: "node"}); err != nil {
		t.Fatal(err)
	}
	err := store.Add(domain.Machine{ID: "2", Name: "node"})
	if !errors.Is(err, ErrNameExists) {
		t.Fatalf("Add duplicate error = %v", err)
	}
}

func TestStorePreservesAmbiguousMatches(t *testing.T) {
	store := New(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "aa000000-0000-4000-8000-000000000000", Name: "one"},
		{ID: "ab000000-0000-4000-8000-000000000000", Name: "two"},
	} {
		if err := store.Add(machine); err != nil {
			t.Fatal(err)
		}
	}
	_, err := store.Resolve("a")
	var ambiguous *identifier.AmbiguousError
	if !errors.As(err, &ambiguous) || len(ambiguous.Matches) != 2 {
		t.Fatalf("Resolve(a) error = %#v", err)
	}
}

func TestCloneCopiesDefinitionWithNewIdentity(t *testing.T) {
	store := New(t.TempDir())
	source := domain.Machine{ID: "aa000000-0000-4000-8000-000000000000", Name: "source", Image: "ubuntu", CPUs: 4, State: domain.MachineStopped}
	if err := store.Add(source); err != nil {
		t.Fatal(err)
	}
	clone, err := store.Clone("aa", domain.Machine{ID: "bb000000-0000-4000-8000-000000000000", Name: "copy", CreatedAt: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if clone.Image != "ubuntu" || clone.CPUs != 4 || clone.State != domain.MachineStopped || clone.Name != "copy" {
		t.Fatalf("unexpected clone: %#v", clone)
	}
}

func TestNetworkCannotBeRemovedWhileReferenced(t *testing.T) {
	store := New(t.TempDir())
	network := domain.Network{ID: "aa000000-0000-4000-8000-000000000000", Name: "cluster", Bridge: "vmbaa", MTU: 9000}
	if err := store.AddNetwork(network); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(domain.Machine{ID: "machine", Name: "node", Network: "cluster", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RemoveNetwork("aa"); !errors.Is(err, ErrNetworkInUse) {
		t.Fatalf("RemoveNetwork error = %v, want ErrNetworkInUse", err)
	}
}

func TestImageTagCanBeRebuiltAndResolved(t *testing.T) {
	store := New(t.TempDir())
	if err := store.AddImage(domain.Image{ID: "old", Tag: "demo/base", DiskPath: "/old"}); err != nil {
		t.Fatal(err)
	}
	if err := store.AddImage(domain.Image{ID: "new", Tag: "demo/base", DiskPath: "/new"}); err != nil {
		t.Fatal(err)
	}
	image, err := store.ResolveImage("demo/base")
	if err != nil {
		t.Fatal(err)
	}
	if image.ID != "new" || image.DiskPath != "/new" {
		t.Fatalf("resolved stale image: %#v", image)
	}
	images, err := store.ListImages()
	if err != nil || len(images) != 1 {
		t.Fatalf("ListImages = %#v, %v", images, err)
	}
}

func TestReconcileRuntimesOnlyClearsMatchingSnapshot(t *testing.T) {
	store := New(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "stale", Name: "stale", State: domain.MachineRunning, Runtime: &domain.Runtime{PIDFile: "/run/stale.pid"}},
		{ID: "restarted", Name: "restarted", State: domain.MachineRunning, Runtime: &domain.Runtime{PIDFile: "/run/new.pid"}},
	} {
		if err := store.Add(machine); err != nil {
			t.Fatal(err)
		}
	}
	reconciled, err := store.ReconcileRuntimes(map[string]string{
		"stale": "/run/stale.pid", "restarted": "/run/old.pid",
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(reconciled) != 1 || reconciled[0].ID != "stale" {
		t.Fatalf("reconciled = %#v", reconciled)
	}
	stale, err := store.Resolve("stale")
	if err != nil || stale.State != domain.MachineStopped || stale.Runtime != nil {
		t.Fatalf("stale machine = %#v, %v", stale, err)
	}
	restarted, err := store.Resolve("restarted")
	if err != nil || restarted.State != domain.MachineRunning || restarted.Runtime == nil {
		t.Fatalf("restarted machine = %#v, %v", restarted, err)
	}
}
