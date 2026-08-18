package lifecycle

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/mutation"
	"github.com/awrenn/vm/internal/state"
)

func stoppedDestructionMachine() domain.Machine {
	return domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineStopped}
}

func TestMachineServiceDestroysStoppedMachineWithTypedPlan(t *testing.T) {
	store := state.New(t.TempDir())
	machine := stoppedDestructionMachine()
	machine.Env = map[string]string{"TOKEN": "destruction-plan-secret"}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	machineDir := filepath.Join(store.Dir(), "machines", machine.ID)
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machineDir, "disk.qcow2"), []byte("overlay"), 0o600); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, &fakeBackend{}, nil)

	plan, err := service.PlanDestruction(t.Context(), DestructionRequest{Target: "node"})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Resource() != (mutation.ResourceRef{Kind: mutation.ResourceMachine, ID: machine.ID}) || plan.Operation() != OperationDestroy {
		t.Fatalf("destruction plan identity = %#v, operation %q", plan.Resource(), plan.Operation())
	}
	wantSteps := []Step{StepRemoveMachineRegistration, StepRemoveMachineStorage}
	if !reflect.DeepEqual(plan.Steps(), wantSteps) {
		t.Fatalf("destruction steps = %#v, want %#v", plan.Steps(), wantSteps)
	}
	if target := plan.Target(); target.StoragePath != machineDir || target.State != domain.MachineStopped {
		t.Fatalf("destruction target = %#v", target)
	}
	if rendered := fmt.Sprintf("%#v", plan); strings.Contains(rendered, "destruction-plan-secret") {
		t.Fatalf("destruction plan captured guest environment: %s", rendered)
	}

	removed, err := service.ApplyDestruction(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if removed.ID != machine.ID {
		t.Fatalf("removed machine = %#v", removed)
	}
	if _, err := store.Resolve(t.Context(), machine.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("removed machine resolve error = %v", err)
	}
	if _, err := os.Stat(machineDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed machine storage stat error = %v", err)
	}
}

func TestMachineServiceForceDestructionClearsPublicationsThenKills(t *testing.T) {
	store := state.New(t.TempDir())
	publication := testPublication(8080, 80)
	machine := runningPublicationMachine(publication)
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	runtime := &fakeBackend{}
	service := NewMachineService(store, nil, runtime, nil)

	plan, err := service.PlanDestruction(t.Context(), DestructionRequest{
		Target: "node", Force: true, RemovePublications: true,
	})

	if err != nil {
		t.Fatal(err)
	}
	wantSteps := []Step{
		StepClearPortPublications, StepKillRuntime, StepSaveStoppedState,
		StepRemoveMachineRegistration, StepRemoveMachineStorage,
	}
	if !reflect.DeepEqual(plan.Steps(), wantSteps) {
		t.Fatalf("force destruction steps = %#v, want %#v", plan.Steps(), wantSteps)
	}
	if !plan.Force() || !plan.RemovesPublications() || plan.Reconciliation() != ReconciliationInspectRuntime {
		t.Fatalf("force destruction policy = force %t, publications %t, reconcile %q", plan.Force(), plan.RemovesPublications(), plan.Reconciliation())
	}

	if _, err := service.ApplyDestruction(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	if got, want := join(runtime.commands), "unpublish,kill"; got != want {
		t.Fatalf("runtime calls = %q, want %q", got, want)
	}
	if _, err := store.Resolve(t.Context(), machine.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("force-destroyed machine resolve error = %v", err)
	}
}

func TestMachineServiceDestructionPreservesRemovalDiagnostics(t *testing.T) {
	tests := []struct {
		name    string
		machine domain.Machine
		want    string
		cause   error
	}{
		{
			name: "publications", machine: func() domain.Machine {
				machine := stoppedDestructionMachine()
				machine.Publications = []domain.PortPublication{testPublication(8080, 80)}
				return machine
			}(),
			want: "machine cannot be destroyed while ports are published\n" +
				"  machine: node\n" +
				"  published ports: 1\n" +
				"  hint: use 'vm destroy --force node' to unpublish its ports and destroy it",
		},
		{
			name: "running", machine: domain.Machine{
				ID: "machine-id", Name: "node", State: domain.MachineRunning,
				Runtime: &domain.Runtime{QMPPath: "/qmp"},
			},
			want: "machine cannot be destroyed\n" +
				"  machine: node\n" +
				"  current state: running\n" +
				"  required state: stopped\n" +
				"  hint: run 'vm stop node' first, or use 'vm destroy --force node'",
			cause: state.ErrMachineRunning,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := state.New(t.TempDir())
			if err := store.Add(t.Context(), test.machine); err != nil {
				t.Fatal(err)
			}
			service := NewMachineService(store, nil, &fakeBackend{}, nil)
			_, err := service.PlanDestruction(t.Context(), DestructionRequest{Target: "node"})
			if err == nil || err.Error() != test.want {
				t.Fatalf("PlanDestruction error = %q, want %q", err, test.want)
			}
			if test.cause != nil && !errors.Is(err, test.cause) {
				t.Fatalf("PlanDestruction error does not retain %v", test.cause)
			}
		})
	}
}

func TestMachineServiceDestructionRequiresExplicitStackPolicy(t *testing.T) {
	store := state.New(t.TempDir())
	machine := stoppedDestructionMachine()
	machine.Stack = "lab"
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	service := NewMachineService(store, nil, &fakeBackend{}, nil)

	_, err := service.PlanDestruction(t.Context(), DestructionRequest{Target: "node"})
	want := "machine is managed by a stack\n" +
		"  machine: node\n" +
		"  stack: lab\n" +
		"  hint: use 'vm stack down -f <path>' with the owning stack file"
	if err == nil || err.Error() != want {
		t.Fatalf("PlanDestruction error = %q, want %q", err, want)
	}
	plan, err := service.PlanDestruction(t.Context(), DestructionRequest{Target: "node", AllowStackManaged: true})
	if err != nil {
		t.Fatal(err)
	}
	if !plan.AllowsStackManaged() || plan.Target().Stack != "lab" {
		t.Fatalf("managed destruction policy = %#v", plan)
	}
}

func TestMachineServiceRejectsStaleDestructionPlanBeforeEffects(t *testing.T) {
	store := state.New(t.TempDir())
	machine := stoppedDestructionMachine()
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	runtime := &fakeBackend{}
	service := NewMachineService(store, nil, runtime, nil)
	plan, err := service.PlanDestruction(t.Context(), DestructionRequest{Target: "node"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(t.Context(), machine.ID, func(current *domain.Machine) error {
		current.Publications = append(current.Publications, testPublication(8080, 80))
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	_, err = service.ApplyDestruction(t.Context(), plan)
	want := "machine changed after destruction planning\n" +
		"  machine: node\n" +
		"  change: saved lifecycle, ownership, or publication state changed\n" +
		"  hint: inspect the machine and retry destruction"
	if err == nil || err.Error() != want {
		t.Fatalf("ApplyDestruction error = %q, want %q", err, want)
	}
	if !errors.Is(err, ErrInvalidDestructionPlan) {
		t.Fatal("stale destruction plan does not retain ErrInvalidDestructionPlan")
	}
	if len(runtime.commands) != 0 {
		t.Fatalf("stale destruction plan mutated runtime: %#v", runtime.commands)
	}
	if _, err := store.Resolve(t.Context(), machine.ID); err != nil {
		t.Fatalf("stale destruction plan removed machine: %v", err)
	}
}

func TestMachineServiceReportsOrphanedStorageAfterRemoval(t *testing.T) {
	store := state.New(t.TempDir())
	machine := stoppedDestructionMachine()
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	storageErr := errors.New("permission denied")
	service := NewMachineService(store, nil, &fakeBackend{}, nil)
	service.destruction.removeStorage = func(string) error { return storageErr }
	plan, err := service.PlanDestruction(t.Context(), DestructionRequest{Target: "node"})
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.ApplyDestruction(t.Context(), plan)
	want := "machine was deleted but its storage could not be removed\n" +
		"  machine: node\n" +
		"  orphaned path: " + filepath.Join(store.Dir(), "machines", machine.ID) + "\n" +
		"  hint: inspect and remove the orphaned directory manually"
	if err == nil || err.Error() != want {
		t.Fatalf("ApplyDestruction error = %q, want %q", err, want)
	}
	if !errors.Is(err, storageErr) {
		t.Fatal("storage diagnostic does not retain filesystem failure")
	}
	if _, err := store.Resolve(t.Context(), machine.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("storage failure retained removed machine: %v", err)
	}
}

func TestMachineServiceRejectsUninitializedDestructionPlan(t *testing.T) {
	store := state.New(t.TempDir())
	service := NewMachineService(store, nil, &fakeBackend{}, nil)

	_, err := service.ApplyDestruction(t.Context(), DestructionPlan{})
	want := "machine destruction plan is invalid\n" +
		"  problem: machine destruction plan is uninitialized\n" +
		"  hint: create a new machine destruction plan before applying it"
	if err == nil || err.Error() != want {
		t.Fatalf("ApplyDestruction error = %q, want %q", err, want)
	}
	if !errors.Is(err, ErrInvalidDestructionPlan) {
		t.Fatal("invalid destruction plan does not retain ErrInvalidDestructionPlan")
	}
}
