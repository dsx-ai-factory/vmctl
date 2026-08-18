package network

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/state"
)

const testNetworkID = "aa000000-0000-4000-8000-000000000000"

func TestNetworkServicePlansAndAppliesCreation(t *testing.T) {
	store := state.New(t.TempDir())
	createdAt := time.Date(2026, time.August, 18, 12, 0, 0, 0, time.FixedZone("test", -7*60*60))
	service := NewNetworkService(store, nil)
	service.NewID = func() (string, error) { return testNetworkID, nil }
	service.Now = func() time.Time { return createdAt }

	plan, err := service.PlanCreation(CreationRequest{Name: "private", MTU: 1500})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := plan.Operation(), OperationCreate; got != want {
		t.Fatalf("operation = %q, want %q", got, want)
	}
	if got, want := plan.Resource().ID, testNetworkID; got != want {
		t.Fatalf("resource ID = %q, want %q", got, want)
	}
	if got, want := plan.Steps(), []LifecycleStep{StepRegisterNetwork}; !reflect.DeepEqual(got, want) {
		t.Fatalf("steps = %#v, want %#v", got, want)
	}
	steps := plan.Steps()
	steps[0] = StepDestroyNetworkRuntime
	if got := plan.Steps()[0]; got != StepRegisterNetwork {
		t.Fatalf("mutating returned steps changed plan to %q", got)
	}

	created, err := service.ApplyCreation(t.Context(), plan)
	if err != nil {
		t.Fatal(err)
	}
	if created.ID != testNetworkID || created.Bridge != BridgeNameForID(testNetworkID) || !created.CreatedAt.Equal(createdAt.UTC()) {
		t.Fatalf("created network = %#v", created)
	}
	stored, err := store.ResolveNetwork(t.Context(), testNetworkID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(stored, created) {
		t.Fatalf("stored network = %#v, want %#v", stored, created)
	}
}

func TestNetworkServiceRejectsInvalidCreationMTU(t *testing.T) {
	service := NewNetworkService(state.New(t.TempDir()), nil)
	_, err := service.PlanCreation(CreationRequest{Name: "private", MTU: 100})
	if err == nil {
		t.Fatal("PlanCreation() unexpectedly succeeded")
	}
	const want = "network MTU is invalid\n  received MTU: 100\n  expected range: 576–65535"
	if got := err.Error(); got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
}

func TestNetworkServiceRejectsEmptyCreationName(t *testing.T) {
	service := NewNetworkService(state.New(t.TempDir()), nil)
	_, err := service.PlanCreation(CreationRequest{MTU: 1500})
	if err == nil {
		t.Fatal("PlanCreation() unexpectedly succeeded")
	}
	const want = "network name is required\n  expected value: a non-empty network name"
	if got := err.Error(); got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
}

func TestNetworkServiceRejectsDirectDestructionOfStackNetwork(t *testing.T) {
	store := state.New(t.TempDir())
	network := testNetwork()
	network.Stack = "examples/demo/vm.yaml"
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	service := NewNetworkService(store, nil)

	_, err := service.PlanDestruction(t.Context(), DestructionRequest{Target: network.ID})
	if err == nil {
		t.Fatal("PlanDestruction() unexpectedly succeeded")
	}
	const want = "network is managed by a stack\n  network: private\n  stack: examples/demo/vm.yaml\n  hint: use 'vm stack down -f <path>' with the owning stack file"
	if got := err.Error(); got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	if _, err := service.Destroy(t.Context(), DestructionRequest{Target: network.ID, AllowStackManaged: true}); err != nil {
		t.Fatalf("Destroy(AllowStackManaged) error = %v", err)
	}
}

func TestNetworkServiceRemovesStateBeforeRuntimeCleanup(t *testing.T) {
	store := state.New(t.TempDir())
	network := testNetwork()
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	runtime := &recordingNetworkDestroyer{destroy: func(_ context.Context, got domain.Network) error {
		if got.ID != network.ID {
			t.Fatalf("runtime network = %#v, want %#v", got, network)
		}
		if _, err := store.ResolveNetwork(t.Context(), network.ID); !errors.Is(err, identifier.ErrNotFound) {
			t.Fatalf("network remained registered during runtime cleanup: %v", err)
		}
		return nil
	}}
	service := NewNetworkService(store, runtime)
	plan, err := service.PlanDestruction(t.Context(), DestructionRequest{Target: network.Name})
	if err != nil {
		t.Fatal(err)
	}
	if got, want := plan.Steps(), []LifecycleStep{StepRemoveNetworkRecord, StepDestroyNetworkRuntime}; !reflect.DeepEqual(got, want) {
		t.Fatalf("steps = %#v, want %#v", got, want)
	}
	if got, want := plan.Compensations(), []LifecycleCompensation{{FailureStep: StepDestroyNetworkRuntime, Steps: []LifecycleStep{StepRestoreNetworkRecord}}}; !reflect.DeepEqual(got, want) {
		t.Fatalf("compensations = %#v, want %#v", got, want)
	}
	if plan.Reconciliation() != ReconciliationInspectRuntime {
		t.Fatalf("reconciliation = %q", plan.Reconciliation())
	}
	if _, err := service.ApplyDestruction(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	if runtime.calls != 1 {
		t.Fatalf("runtime calls = %d, want 1", runtime.calls)
	}
}

func TestNetworkServiceRestoresStateAfterRuntimeCleanupFailure(t *testing.T) {
	store := state.New(t.TempDir())
	network := testNetwork()
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	runtimeErr := errors.New("remove namespace")
	service := NewNetworkService(store, &recordingNetworkDestroyer{destroy: func(context.Context, domain.Network) error { return runtimeErr }})

	_, err := service.Destroy(t.Context(), DestructionRequest{Target: network.ID})
	var cleanup *RuntimeCleanupError
	if !errors.As(err, &cleanup) || !errors.Is(err, runtimeErr) {
		t.Fatalf("Destroy() error = %T %v", err, err)
	}
	if cleanup.Network.ID != network.ID {
		t.Fatalf("cleanup network = %#v", cleanup.Network)
	}
	if restored, resolveErr := store.ResolveNetwork(t.Context(), network.ID); resolveErr != nil || !reflect.DeepEqual(restored, network) {
		t.Fatalf("restored network = %#v, %v", restored, resolveErr)
	}
}

func TestNetworkServiceReportsRuntimeAndRollbackFailure(t *testing.T) {
	base := state.New(t.TempDir())
	network := testNetwork()
	if err := base.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	runtimeErr := errors.New("remove namespace")
	rollbackErr := errors.New("restore network")
	store := &failingNetworkRestoreStore{LifecycleStore: base, err: rollbackErr}
	service := NewNetworkService(store, &recordingNetworkDestroyer{destroy: func(context.Context, domain.Network) error { return runtimeErr }})

	_, err := service.Destroy(t.Context(), DestructionRequest{Target: network.ID})
	if !errors.Is(err, runtimeErr) || !errors.Is(err, rollbackErr) || !errors.Is(err, ErrRuntimeStateDisagreement) {
		t.Fatalf("Destroy() error = %v", err)
	}
	const want = "network runtime cleanup failed and its saved state could not be restored\n  network: private\n  possible saved state: deleted\n  possible runtime state: present\n  hint: inspect the state database and network namespace before retrying"
	if got := err.Error(); got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
}

func TestNetworkServiceRejectsStaleDestructionPlan(t *testing.T) {
	store := state.New(t.TempDir())
	network := testNetwork()
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	runtime := &recordingNetworkDestroyer{}
	service := NewNetworkService(store, runtime)
	plan, err := service.PlanDestruction(t.Context(), DestructionRequest{Target: network.ID})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.RemoveNetwork(t.Context(), network.ID); err != nil {
		t.Fatal(err)
	}
	network.MTU = 9000
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}

	_, err = service.ApplyDestruction(t.Context(), plan)
	if err == nil || !errors.Is(err, ErrInvalidLifecyclePlan) {
		t.Fatalf("ApplyDestruction() error = %v", err)
	}
	const want = "network changed after lifecycle planning\n  network: private\n  change: saved network identity, ownership, or runtime locator changed\n  hint: inspect the network and retry the operation"
	if got := err.Error(); got != want {
		t.Fatalf("error = %q, want %q", got, want)
	}
	if runtime.calls != 0 {
		t.Fatalf("runtime calls = %d, want 0", runtime.calls)
	}
	if _, resolveErr := store.ResolveNetwork(t.Context(), network.ID); resolveErr != nil {
		t.Fatalf("changed network was removed: %v", resolveErr)
	}
}

func TestNetworkServiceRejectsNetworkChangeInsideRemovalTransaction(t *testing.T) {
	base := state.New(t.TempDir())
	network := testNetwork()
	if err := base.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	store := &racingNetworkStore{Store: base}
	runtime := &recordingNetworkDestroyer{}
	service := NewNetworkService(store, runtime)
	plan, err := service.PlanDestruction(t.Context(), DestructionRequest{Target: network.ID})
	if err != nil {
		t.Fatal(err)
	}

	_, err = service.ApplyDestruction(t.Context(), plan)
	if !errors.Is(err, ErrInvalidLifecyclePlan) || !strings.Contains(err.Error(), "changed after lifecycle planning") {
		t.Fatalf("ApplyDestruction() error = %v", err)
	}
	if runtime.calls != 0 {
		t.Fatalf("runtime calls = %d, want 0", runtime.calls)
	}
	if current, resolveErr := base.ResolveNetwork(t.Context(), network.ID); resolveErr != nil || current.NamespacePID != 42 {
		t.Fatalf("changed network = %#v, %v", current, resolveErr)
	}
}

func TestNetworkServiceRejectsUninitializedPlans(t *testing.T) {
	service := NewNetworkService(state.New(t.TempDir()), nil)
	_, err := service.ApplyCreation(t.Context(), CreationPlan{})
	if !errors.Is(err, ErrInvalidLifecyclePlan) {
		t.Fatalf("ApplyCreation() error = %v", err)
	}
	const wantCreation = "network lifecycle plan is invalid\n  problem: network creation plan is uninitialized\n  hint: create a new network lifecycle plan before applying it"
	if got := err.Error(); got != wantCreation {
		t.Fatalf("creation error = %q, want %q", got, wantCreation)
	}
	_, err = service.ApplyDestruction(t.Context(), DestructionPlan{})
	if !errors.Is(err, ErrInvalidLifecyclePlan) {
		t.Fatalf("ApplyDestruction() error = %v", err)
	}
	const wantDestruction = "network lifecycle plan is invalid\n  problem: network destruction plan is uninitialized\n  hint: create a new network lifecycle plan before applying it"
	if got := err.Error(); got != wantDestruction {
		t.Fatalf("destruction error = %q, want %q", got, wantDestruction)
	}
}

type recordingNetworkDestroyer struct {
	destroy func(context.Context, domain.Network) error
	calls   int
}

func (d *recordingNetworkDestroyer) Destroy(ctx context.Context, network domain.Network) error {
	d.calls++
	if d.destroy != nil {
		return d.destroy(ctx, network)
	}
	return nil
}

type failingNetworkRestoreStore struct {
	LifecycleStore
	err error
}

func (s *failingNetworkRestoreStore) AddNetwork(context.Context, domain.Network) error { return s.err }

type racingNetworkStore struct {
	*state.Store
}

func (s *racingNetworkStore) RemoveNetworkIf(ctx context.Context, target string, check func(domain.Network) error) (domain.Network, error) {
	network, err := s.ResolveNetwork(ctx, target)
	if err != nil {
		return domain.Network{}, err
	}
	if err := s.UpdateNetworkNamespacePID(ctx, network.ID, 42); err != nil {
		return domain.Network{}, err
	}
	return s.Store.RemoveNetworkIf(ctx, target, check)
}

func testNetwork() domain.Network {
	return domain.Network{
		ID: testNetworkID, Name: "private", Bridge: BridgeNameForID(testNetworkID), MTU: 1500,
		CreatedAt: time.Date(2026, time.August, 18, 19, 0, 0, 0, time.UTC),
	}
}
