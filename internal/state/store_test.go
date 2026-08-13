package state

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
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

func TestVersionOneStateMigratesExplicitSSHMetadataIdempotently(t *testing.T) {
	dir := t.TempDir()
	legacy := `{"version":1,"machines":[{"id":"machine","name":"node","ssh_user":"vm","state":"stopped"}],"networks":[],"images":[{"id":"image","tag":"demo/base","ssh_user":"vm"}]}`
	if err := os.WriteFile(filepath.Join(dir, "state.json"), []byte(legacy), 0o600); err != nil {
		t.Fatal(err)
	}
	store := New(dir)
	machine, err := store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	if machine.Probes == nil || machine.Probes.Readiness.Provider != "ssh" {
		t.Fatalf("machine = %#v", machine)
	}
	data, err := os.ReadFile(filepath.Join(dir, "state.json"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), `"version": 2`) {
		t.Fatalf("state was not migrated: %s", data)
	}
	if _, err := New(dir).Resolve("node"); err != nil {
		t.Fatal(err)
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
