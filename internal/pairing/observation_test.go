package pairing

import (
	"context"
	"reflect"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
)

type observingPairRuntime struct {
	reconciled []domain.NetworkPair
	observed   []domain.NetworkPair
	result     domain.PairObservation
	deadline   bool
}

func (r *observingPairRuntime) Reconcile(_ context.Context, pair domain.NetworkPair) error {
	r.reconciled = append(r.reconciled, pair)
	return nil
}

func (*observingPairRuntime) Remove(context.Context, domain.NetworkPair) error { return nil }

func (r *observingPairRuntime) ObservePair(ctx context.Context, pair domain.NetworkPair) domain.PairObservation {
	r.observed = append(r.observed, pair)
	_, r.deadline = ctx.Deadline()
	return r.result
}

func addObservedPair(t *testing.T, store *state.Store, id, networkID, networkName string, exchange domain.PairExchangeState) domain.NetworkPair {
	t.Helper()
	now := time.Date(2026, 8, 18, 12, 0, 0, 0, time.UTC)
	if err := store.AddNetwork(domain.Network{ID: networkID, Name: networkName, Bridge: "vmbfabric", MTU: 1300, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	pair := domain.NetworkPair{
		ID: id, ProtocolVersion: 2, LocalNetworkID: networkID, Role: domain.PairOfferer,
		ExchangeState: exchange, ApplyState: domain.PairNotApplied, CreatedAt: now, UpdatedAt: now,
		Segments: []domain.PairSegment{{PairID: id, NetworkID: networkID, NetworkName: networkName, SegmentID: id, VNI: 7700, Port: 4789, MTU: 1300}},
	}
	if err := store.AddNetworkPair(pair); err != nil {
		t.Fatal(err)
	}
	return pair
}

func TestPairingServiceListsAndInspectsFreshRuntime(t *testing.T) {
	store := state.New(t.TempDir())
	pair := addObservedPair(t, store, "bb000000-0000-4000-8000-000000000002", "network-id", "fabric", domain.PairConfigured)
	observedAt := time.Date(2026, 8, 18, 13, 0, 0, 0, time.UTC)
	runtime := &observingPairRuntime{result: domain.PairObservation{
		Runtime: domain.PairRuntimeReady, LatestHandshake: observedAt.Add(-time.Minute), ObservedAt: observedAt,
	}}
	service := NewService(store, runtime)

	statuses, err := service.List(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(statuses) != 1 || !reflect.DeepEqual(statuses[0], PairStatus{Configuration: pair, Runtime: runtime.result}) {
		t.Fatalf("List() = %#v", statuses)
	}
	status, err := service.Inspect(context.Background(), pair.ID[:8])
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(status, statuses[0]) || len(runtime.observed) != 2 || !runtime.deadline {
		t.Fatalf("Inspect() = %#v, observed = %#v, deadline = %t", status, runtime.observed, runtime.deadline)
	}
}

func TestPairingServiceReportsUnavailableObservation(t *testing.T) {
	store := state.New(t.TempDir())
	pair := addObservedPair(t, store, "bb000000-0000-4000-8000-000000000002", "network-id", "fabric", domain.PairConfigured)
	now := time.Date(2026, 8, 18, 13, 0, 0, 0, time.UTC)
	service := NewService(store, nil)
	service.Now = func() time.Time { return now }

	status, err := service.Inspect(context.Background(), pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	want := domain.PairObservation{Runtime: domain.PairRuntimeUnknown, Detail: "pair runtime is unavailable", ObservedAt: now}
	if status.Configuration.ID != pair.ID || !reflect.DeepEqual(status.Runtime, want) {
		t.Fatalf("Inspect() = %#v, want runtime %#v", status, want)
	}
}

func TestPairingServiceReconcilesAndReturnsObservation(t *testing.T) {
	store := state.New(t.TempDir())
	pair := addObservedPair(t, store, "bb000000-0000-4000-8000-000000000002", "network-id", "fabric", domain.PairConfigured)
	runtime := &observingPairRuntime{result: domain.PairObservation{Runtime: domain.PairRuntimeReady, ObservedAt: time.Now().UTC()}}
	service := NewService(store, runtime)

	status, err := service.Reconcile(context.Background(), pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	if status.Configuration.ID != pair.ID || status.Runtime.Runtime != domain.PairRuntimeReady || len(runtime.reconciled) != 1 || len(runtime.observed) != 1 {
		t.Fatalf("Reconcile() = %#v, reconciled = %#v, observed = %#v", status, runtime.reconciled, runtime.observed)
	}
}
