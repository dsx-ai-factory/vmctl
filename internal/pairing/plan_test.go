package pairing

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/mutation"
	"github.com/awrenn/vm/internal/state"
)

type countingKeys struct {
	calls int
}

func (k *countingKeys) Generate() (KeyPair, error) {
	k.calls++
	return KeyPair{
		Private: "AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=",
		Public:  "AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI=",
	}, nil
}

type recordingPairRuntime struct {
	reconciles int
	removes    int
	err        error
}

type failingPairRegistrationStore struct {
	*state.Store
	addErr error
}

func (s *failingPairRegistrationStore) AddNetworkPair(_ context.Context, pair domain.NetworkPair) error {
	if err := os.Remove(pair.PrivateKeyPath); err != nil {
		return err
	}
	if err := os.Mkdir(pair.PrivateKeyPath, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(pair.PrivateKeyPath, "retained"), []byte("force cleanup failure"), 0o600); err != nil {
		return err
	}
	return s.addErr
}

func (r *recordingPairRuntime) Reconcile(context.Context, domain.NetworkPair) error {
	r.reconciles++
	return r.err
}

func (r *recordingPairRuntime) Remove(context.Context, domain.NetworkPair) error {
	r.removes++
	return r.err
}

func (*recordingPairRuntime) ObservePair(context.Context, domain.NetworkPair) domain.PairObservation {
	return domain.PairObservation{Runtime: domain.PairRuntimeAbsent}
}

func TestOfferPlanIsReadOnlySecretFreeAndExposesCommonLifecycleView(t *testing.T) {
	store := state.New(t.TempDir())
	network := addPairNetwork(t, store, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "lab", 1300)
	keys := &countingKeys{}
	service := PairingService{Store: store, Keys: keys, NewID: func() (string, error) {
		return "bb000000-0000-4000-8000-000000000002", nil
	}}

	plan, err := service.PlanOffer(t.Context(), network, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if err != nil {
		t.Fatal(err)
	}
	var shared mutation.Plan = plan
	if got := shared.Resource(); got != (mutation.ResourceRef{Kind: mutation.ResourceNetworkPair, ID: "bb000000-0000-4000-8000-000000000002"}) {
		t.Fatalf("resource = %#v", got)
	}
	wantSteps := []mutation.Step{StepGeneratePrivateKey, StepWritePrivateKey, StepRegisterPair}
	if plan.Operation() != OperationOffer || !reflect.DeepEqual(plan.Steps(), wantSteps) {
		t.Fatalf("operation = %q, steps = %#v", plan.Operation(), plan.Steps())
	}
	steps := plan.Steps()
	steps[0] = StepRemovePair
	compensations := plan.Compensations()
	compensations[0].Steps[0] = StepRemovePair
	if !reflect.DeepEqual(plan.Steps(), wantSteps) || plan.Compensations()[0].Steps[0] != StepRemovePrivateKey {
		t.Fatal("pair plan accessors exposed mutable internal slices")
	}
	if pair := plan.Pair(); pair.PrivateKeyPath != "" || pair.PublicKey != "" {
		t.Fatalf("planned pair contains generated key material: %#v", pair)
	}
	if keys.calls != 0 {
		t.Fatalf("key generation calls after planning = %d", keys.calls)
	}
	if pairs, err := store.ListNetworkPairs(t.Context()); err != nil || len(pairs) != 0 {
		t.Fatalf("pairs after planning = %#v, %v", pairs, err)
	}
}

func TestApplyOfferRejectsUninitializedPlanBeforeKeyGeneration(t *testing.T) {
	store := state.New(t.TempDir())
	keys := &countingKeys{}
	service := PairingService{Store: store, Keys: keys}
	if _, _, err := service.ApplyOffer(t.Context(), Plan{}); !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("ApplyOffer error = %v, want ErrInvalidPlan", err)
	} else if !diagnostic.IsCode(err, diagnostic.CodeInternal) {
		t.Fatalf("ApplyOffer error code = %v, want internal", err)
	}
	if keys.calls != 0 {
		t.Fatalf("key generation calls = %d, want 0", keys.calls)
	}
}

func TestApplyOfferRejectsStalePlanBeforeKeyOrStateMutation(t *testing.T) {
	store := state.New(t.TempDir())
	network := addPairNetwork(t, store, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "lab", 1300)
	keys := &countingKeys{}
	service := PairingService{Store: store, Keys: keys, NewID: func() (string, error) {
		return "bb000000-0000-4000-8000-000000000002", nil
	}}
	plan, err := service.PlanOffer(t.Context(), network, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if err != nil {
		t.Fatal(err)
	}
	concurrent := plan.Pair()
	concurrent.PublicKey = "other-public-key"
	concurrent.PrivateKeyPath = "/not/generated/by-the-plan"
	concurrent.CreatedAt = time.Now().UTC()
	concurrent.UpdatedAt = concurrent.CreatedAt
	if err := store.AddNetworkPair(t.Context(), concurrent); err != nil {
		t.Fatal(err)
	}

	_, _, err = service.ApplyOffer(t.Context(), plan)
	if !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("ApplyOffer error = %v, want ErrInvalidPlan", err)
	} else if !diagnostic.IsCode(err, diagnostic.CodeConflict) {
		t.Fatalf("ApplyOffer error code = %v, want conflict", err)
	}
	want := "network pair changed after planning\n" +
		"  pair: bb000000-0000-4000-8000-000000000002\n" +
		"  change: local network became paired\n" +
		"  hint: inspect the network pair and retry the operation"
	if err.Error() != want {
		t.Fatalf("ApplyOffer error = %q, want %q", err, want)
	}
	if keys.calls != 0 {
		t.Fatalf("key generation calls = %d, want 0", keys.calls)
	}
}

func TestApplyOfferRetainsRegistrationAndKeyCleanupFailures(t *testing.T) {
	base := state.New(t.TempDir())
	network := addPairNetwork(t, base, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "lab", 1300)
	registrationErr := errors.New("register pair failed")
	store := &failingPairRegistrationStore{Store: base, addErr: registrationErr}
	service := PairingService{Store: store, Keys: &countingKeys{}, NewID: func() (string, error) {
		return "bb000000-0000-4000-8000-000000000002", nil
	}}
	plan, err := service.PlanOffer(t.Context(), network, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if err != nil {
		t.Fatal(err)
	}

	_, _, err = service.ApplyOffer(t.Context(), plan)
	if !errors.Is(err, registrationErr) {
		t.Fatalf("ApplyOffer error = %v, want registration cause", err)
	}
	var structured *diagnostic.Error
	if !errors.As(err, &structured) || len(structured.Related) != 1 || !strings.Contains(err.Error(), "private key could not be removed") {
		t.Fatalf("ApplyOffer error = %v", err)
	}
	if pairs, listErr := base.ListNetworkPairs(t.Context()); listErr != nil || len(pairs) != 0 {
		t.Fatalf("pairs after failed registration = %#v, %v", pairs, listErr)
	}
}

func TestCompletePlanRejectsStateChangeBeforePeerMutation(t *testing.T) {
	offerStore := state.New(t.TempDir())
	acceptStore := state.New(t.TempDir())
	offerNetwork := addPairNetwork(t, offerStore, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "lab", 1300)
	acceptNetwork := addPairNetwork(t, acceptStore, "b0598aaf-7e44-4288-b552-09b6c7960ac5", "remote", 1300)
	offerService := PairingService{Store: offerStore}
	acceptService := PairingService{Store: acceptStore}
	_, offer, err := offerService.Offer(t.Context(), offerNetwork, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if err != nil {
		t.Fatal(err)
	}
	_, response, err := acceptService.Accept(t.Context(), acceptNetwork, offer, AcceptOptions{})
	if err != nil {
		t.Fatal(err)
	}
	plan, err := offerService.PlanComplete(t.Context(), offerNetwork, response)
	if err != nil {
		t.Fatal(err)
	}
	if plan.Pair().RemotePublicKey == "" || plan.Reconciliation() != ReconciliationApplyPair {
		t.Fatalf("complete plan = %#v", plan)
	}
	changed, err := offerStore.NetworkPair(t.Context(), plan.Pair().ID)
	if err != nil {
		t.Fatal(err)
	}
	changed.ApplyState = domain.PairApplying
	if err := offerStore.UpdateNetworkPair(t.Context(), changed); err != nil {
		t.Fatal(err)
	}

	if _, err := offerService.ApplyComplete(t.Context(), plan); !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("ApplyComplete error = %v, want ErrInvalidPlan", err)
	} else if !diagnostic.IsCode(err, diagnostic.CodeConflict) {
		t.Fatalf("ApplyComplete error code = %v, want conflict", err)
	}
	current, err := offerStore.NetworkPair(t.Context(), changed.ID)
	if err != nil || current.RemotePublicKey != "" {
		t.Fatalf("pair after stale apply = %#v, %v", current, err)
	}
}

func TestRemoveRuntimeFailurePreservesKeyAndPairForRetry(t *testing.T) {
	store := state.New(t.TempDir())
	network := addPairNetwork(t, store, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "lab", 1300)
	service := PairingService{Store: store}
	pair, _, err := service.Offer(t.Context(), network, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if err != nil {
		t.Fatal(err)
	}
	pair.ExchangeState = domain.PairConfigured
	if err := store.UpdateNetworkPair(t.Context(), pair); err != nil {
		t.Fatal(err)
	}
	runtimeErr := errors.New("runtime removal failed")
	runtime := &recordingPairRuntime{err: runtimeErr}
	service.Runtime = runtime
	plan, err := service.PlanRemove(t.Context(), pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantSteps := []mutation.Step{StepRemoveRuntime, StepRemovePrivateKey, StepRemovePair}
	if !reflect.DeepEqual(plan.Steps(), wantSteps) {
		t.Fatalf("remove steps = %#v", plan.Steps())
	}

	if err := service.ApplyRemove(t.Context(), plan); !errors.Is(err, runtimeErr) {
		t.Fatalf("ApplyRemove error = %v", err)
	}
	if runtime.removes != 1 {
		t.Fatalf("runtime removes = %d", runtime.removes)
	}
	if _, err := os.Stat(pair.PrivateKeyPath); err != nil {
		t.Fatalf("private key after runtime failure: %v", err)
	}
	if _, err := store.NetworkPair(t.Context(), pair.ID); err != nil {
		t.Fatalf("pair after runtime failure: %v", err)
	}
}

func TestRemovePendingOfferSkipsRuntimeTeardown(t *testing.T) {
	store := state.New(t.TempDir())
	network := addPairNetwork(t, store, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "lab", 1300)
	runtime := &recordingPairRuntime{}
	service := PairingService{Store: store, Runtime: runtime}
	pair, _, err := service.Offer(t.Context(), network, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if err != nil {
		t.Fatal(err)
	}

	plan, err := service.PlanRemove(t.Context(), pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	wantSteps := []mutation.Step{StepRemovePrivateKey, StepRemovePair}
	if !reflect.DeepEqual(plan.Steps(), wantSteps) {
		t.Fatalf("pending remove steps = %#v, want %#v", plan.Steps(), wantSteps)
	}
	if err := service.ApplyRemove(t.Context(), plan); err != nil {
		t.Fatal(err)
	}
	if runtime.removes != 0 {
		t.Fatalf("runtime removes = %d, want 0", runtime.removes)
	}
}

func TestRemoveConfiguredPairRequiresRuntimeBackend(t *testing.T) {
	store := state.New(t.TempDir())
	network := addPairNetwork(t, store, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "lab", 1300)
	service := PairingService{Store: store}
	pair, _, err := service.Offer(t.Context(), network, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if err != nil {
		t.Fatal(err)
	}
	pair.ExchangeState = domain.PairConfigured
	if err := store.UpdateNetworkPair(t.Context(), pair); err != nil {
		t.Fatal(err)
	}

	_, err = service.PlanRemove(t.Context(), pair.ID)
	want := "network pair runtime is unavailable\n" +
		"  pair: " + pair.ID + "\n" +
		"  required runtime: WireGuard\n" +
		"  hint: retry where the network pair runtime is available"
	if err == nil || err.Error() != want || !diagnostic.IsCode(err, diagnostic.CodeUnavailable) {
		t.Fatalf("PlanRemove error = %q, want %q", err, want)
	}
	if _, statErr := os.Stat(pair.PrivateKeyPath); statErr != nil {
		t.Fatalf("private key after rejected removal: %v", statErr)
	}
	if _, lookupErr := store.NetworkPair(t.Context(), pair.ID); lookupErr != nil {
		t.Fatalf("pair after rejected removal: %v", lookupErr)
	}
}
