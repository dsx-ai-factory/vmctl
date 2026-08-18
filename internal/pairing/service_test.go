package pairing

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/state"
)

func addPairNetwork(t *testing.T, store *state.Store, id, name string, mtu int) domain.Network {
	t.Helper()
	network := domain.Network{ID: id, Name: name, Bridge: "vmb" + id[:8], MTU: mtu, CreatedAt: time.Now().UTC()}
	if err := store.AddNetwork(network); err != nil {
		t.Fatal(err)
	}
	return network
}

func TestOfferAcceptCompletePairsNetworksAndPersistsOnlyPrivateKeyPath(t *testing.T) {
	offerStore := state.New(filepath.Join(t.TempDir(), "offer"))
	acceptStore := state.New(filepath.Join(t.TempDir(), "accept"))
	offerNetwork := addPairNetwork(t, offerStore, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "lab", 1300)
	acceptNetwork := addPairNetwork(t, acceptStore, "b0598aaf-7e44-4288-b552-09b6c7960ac5", "remote-lab", 1300)
	now := func() time.Time { return time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC) }
	offerService := PairingService{Store: offerStore, Now: now}
	acceptService := PairingService{Store: acceptStore, Now: now}

	offerPair, offer, err := offerService.Offer(offerNetwork, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if err != nil {
		t.Fatal(err)
	}
	private, err := os.ReadFile(offerPair.PrivateKeyPath)
	if err != nil || string(private) == "" {
		t.Fatalf("private key artifact = %q, %v", private, err)
	}
	info, _ := os.Stat(offerPair.PrivateKeyPath)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("private key mode = %o", info.Mode().Perm())
	}
	if offer.Network.Name != "lab" || offer.Segment.ID != offer.PairID || offer.Segment.VNI == 0 {
		t.Fatalf("derived offer = %#v", offer)
	}

	acceptPair, response, err := acceptService.Accept(acceptNetwork, offer, AcceptOptions{PersistentKeepalive: 25})
	if err != nil {
		t.Fatal(err)
	}
	if acceptPair.LocalAddress != offerPair.RemoteAddress || acceptPair.RemoteAddress != offerPair.LocalAddress {
		t.Fatalf("pair addresses do not mirror: offer=%#v accept=%#v", offerPair, acceptPair)
	}
	if acceptPair.ListenPort != 0 || acceptPair.RemoteNetworkName != "lab" {
		t.Fatalf("responder pair = %#v", acceptPair)
	}
	completed, err := offerService.Complete(offerNetwork, response)
	if err != nil {
		t.Fatal(err)
	}
	if completed.RemotePublicKey != acceptPair.PublicKey || completed.ExchangeState != domain.PairConfigured || completed.RemoteNetworkName != "remote-lab" {
		t.Fatalf("completed pair = %#v", completed)
	}
	encoded, err := EncodeOffer(offer)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(encoded, strings.TrimSpace(string(private))) || strings.Contains(response.PublicKey, strings.TrimSpace(string(private))) {
		t.Fatal("private key escaped into public material")
	}
}

func TestAdvertisingResponderUsesAdvertisedEndpointPort(t *testing.T) {
	offerStore := state.New(filepath.Join(t.TempDir(), "offer"))
	acceptStore := state.New(filepath.Join(t.TempDir(), "accept"))
	offerNetwork := addPairNetwork(t, offerStore, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "fabric", 1300)
	acceptNetwork := addPairNetwork(t, acceptStore, "b0598aaf-7e44-4288-b552-09b6c7960ac5", "fabric", 1300)
	_, offer, err := (PairingService{Store: offerStore}).Offer(offerNetwork, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if err != nil {
		t.Fatal(err)
	}
	pair, _, err := (PairingService{Store: acceptStore}).Accept(acceptNetwork, offer, AcceptOptions{Endpoint: "10.0.0.20:51999"})
	if err != nil {
		t.Fatal(err)
	}
	if pair.ListenPort != 51999 {
		t.Fatalf("advertising responder listen port = %d", pair.ListenPort)
	}
}

func TestAcceptRejectsNetworkMTUMismatch(t *testing.T) {
	offerStore := state.New(filepath.Join(t.TempDir(), "offer"))
	acceptStore := state.New(filepath.Join(t.TempDir(), "accept"))
	offerNetwork := addPairNetwork(t, offerStore, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "lab", 1300)
	acceptNetwork := addPairNetwork(t, acceptStore, "b0598aaf-7e44-4288-b552-09b6c7960ac5", "lab", 1400)
	_, offer, err := (PairingService{Store: offerStore}).Offer(offerNetwork, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := (PairingService{Store: acceptStore}).Accept(acceptNetwork, offer, AcceptOptions{}); err == nil || !strings.Contains(err.Error(), "network MTUs do not match") {
		t.Fatalf("Accept error = %v", err)
	}
}

func TestCancelAndRemoveDeletePairKeysAndState(t *testing.T) {
	store := state.New(filepath.Join(t.TempDir(), "state"))
	service := PairingService{Store: store}
	network := addPairNetwork(t, store, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "lab", 1300)
	pending, _, err := service.Offer(network, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Cancel(pending); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pending.PrivateKeyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled private key stat error = %v", err)
	}
	if _, err := store.NetworkPair(pending.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("cancelled pair lookup error = %v", err)
	}
	configured, _, err := service.Offer(network, OfferOptions{Endpoint: "10.0.0.10:51820"})
	if err != nil {
		t.Fatal(err)
	}
	configured.ExchangeState = domain.PairConfigured
	if err := store.UpdateNetworkPair(configured); err != nil {
		t.Fatal(err)
	}
	if err := service.Cancel(configured); err == nil {
		t.Fatal("Cancel accepted a configured pair")
	}
	if err := service.Remove(configured); err != nil {
		t.Fatal(err)
	}
	if _, err := store.NetworkPair(configured.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("removed pair lookup error = %v", err)
	}
}
