//go:build recoverytest

package pairing

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/awrenn/vm/internal/action"
	"github.com/awrenn/vm/internal/recoverymatrix"
	"github.com/awrenn/vm/internal/state"
)

func TestOfferRemovesKeyWhenPublicationAcknowledgementIsLost(t *testing.T) {
	store := state.MustNew(t.TempDir())
	network := addPairNetwork(t, store, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "lab", 1300)
	const pairID = "bb000000-0000-4000-8000-000000000002"
	service := PairingService{
		Store: store,
		Keys:  &countingKeys{},
		NewID: func() (string, error) { return pairID, nil },
	}
	controller := recoverymatrix.NewInjector(recoverymatrix.Injection{
		Occurrence: 1,
		Phase:      recoverymatrix.After,
	})
	_, _, err := service.Offer(action.WithController(t.Context(), controller), network, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if !errors.Is(err, recoverymatrix.ErrInjected) {
		t.Fatalf("Offer() error = %v; events = %#v", err, controller.Events())
	}
	keyPath := filepath.Join(store.Dir(), "pairs", pairID, "private.key")
	if _, statErr := os.Stat(keyPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("private key remains at %s: %v", keyPath, statErr)
	}
	if pairs, listErr := store.ListNetworkPairs(t.Context()); listErr != nil || len(pairs) != 0 {
		t.Fatalf("network pairs = %#v, %v", pairs, listErr)
	}

	retried, _, retryErr := service.Offer(t.Context(), network, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if retryErr != nil || retried.ID != pairID {
		t.Fatalf("retry Offer() = %#v, %v", retried, retryErr)
	}
}
