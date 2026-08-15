package pairing

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/identifier"
	vmstack "github.com/awrenn/vm/internal/stack"
	"github.com/awrenn/vm/internal/state"
)

func TestOfferAcceptCompletePersistsOnlyPrivateKeyPath(t *testing.T) {
	offerStore := state.New(filepath.Join(t.TempDir(), "offer"))
	acceptStore := state.New(filepath.Join(t.TempDir(), "accept"))
	now := func() time.Time { return time.Date(2026, 8, 15, 12, 0, 0, 0, time.UTC) }
	offerService := Service{Store: offerStore, Now: now}
	acceptService := Service{Store: acceptStore, Now: now}
	segment := &vmstack.CrossNodeConfig{Segment: "9a8f5d98-7f87-4a75-9f67-dbe3113e2687", VNI: 7700, Port: 4789}
	offerConfig := vmstack.Config{Name: "site-a", Source: "/site-a/vm.yaml", Networks: map[string]vmstack.NetworkConfig{"provisioning": {MTU: 1300, CrossNode: segment}}}
	acceptConfig := vmstack.Config{Name: "site-b", Source: "/site-b/vm.yaml", Networks: map[string]vmstack.NetworkConfig{"remote": {MTU: 1300, CrossNode: segment}}}

	offerPair, offer, err := offerService.Offer(offerConfig, OfferOptions{Endpoint: "203.0.113.10:51820"})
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

	acceptPair, response, err := acceptService.Accept(acceptConfig, offer, AcceptOptions{PersistentKeepalive: 25})
	if err != nil {
		t.Fatal(err)
	}
	if acceptPair.LocalAddress != offerPair.RemoteAddress || acceptPair.RemoteAddress != offerPair.LocalAddress {
		t.Fatalf("pair addresses do not mirror: offer=%#v accept=%#v", offerPair, acceptPair)
	}
	if acceptPair.ListenPort != 0 {
		t.Fatalf("responder listen port = %d, want automatic", acceptPair.ListenPort)
	}
	completed, err := offerService.Complete(offerConfig, response)
	if err != nil {
		t.Fatal(err)
	}
	if completed.RemotePublicKey != acceptPair.PublicKey || completed.State != "paired" {
		t.Fatalf("completed pair = %#v", completed)
	}
	encoded, err := EncodeOffer(offer)
	if err != nil {
		t.Fatal(err)
	}
	if string(private) != "" && (strings.Contains(encoded, strings.TrimSpace(string(private))) || strings.Contains(response.PublicKey, strings.TrimSpace(string(private)))) {
		t.Fatal("private key escaped into public material")
	}
}

func TestAdvertisingResponderUsesAdvertisedEndpointPort(t *testing.T) {
	offerStore := state.New(filepath.Join(t.TempDir(), "offer"))
	acceptStore := state.New(filepath.Join(t.TempDir(), "accept"))
	segment := &vmstack.CrossNodeConfig{Segment: "9a8f5d98-7f87-4a75-9f67-dbe3113e2687", VNI: 7700, Port: 4789}
	offerConfig := vmstack.Config{Name: "site-a", Source: "/site-a/vm.yaml", Networks: map[string]vmstack.NetworkConfig{"fabric": {MTU: 1300, CrossNode: segment}}}
	acceptConfig := vmstack.Config{Name: "site-b", Source: "/site-b/vm.yaml", Networks: map[string]vmstack.NetworkConfig{"fabric": {MTU: 1300, CrossNode: segment}}}
	_, offer, err := (Service{Store: offerStore}).Offer(offerConfig, OfferOptions{Endpoint: "203.0.113.10:51820"})
	if err != nil {
		t.Fatal(err)
	}
	pair, _, err := (Service{Store: acceptStore}).Accept(acceptConfig, offer, AcceptOptions{Endpoint: "203.0.113.20:51999"})
	if err != nil {
		t.Fatal(err)
	}
	if pair.ListenPort != 51999 {
		t.Fatalf("advertising responder listen port = %d", pair.ListenPort)
	}
}

func TestCancelAndRemoveDeletePairKeysAndState(t *testing.T) {
	store := state.New(filepath.Join(t.TempDir(), "state"))
	service := Service{Store: store}
	config := vmstack.Config{Name: "site", Source: "/site/vm.yaml"}
	pending, _, err := service.Offer(config, OfferOptions{Endpoint: "203.0.113.10:51820"})
	if err != nil {
		t.Fatal(err)
	}
	if err := service.Cancel(pending); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pending.PrivateKeyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("cancelled private key stat error = %v", err)
	}
	if _, err := store.StackPair(pending.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("cancelled pair lookup error = %v", err)
	}
	paired, _, err := service.Offer(config, OfferOptions{Endpoint: "203.0.113.10:51820"})
	if err != nil {
		t.Fatal(err)
	}
	paired.State = "paired"
	if err := store.UpdateStackPair(paired); err != nil {
		t.Fatal(err)
	}
	if err := service.Cancel(paired); err == nil {
		t.Fatal("Cancel accepted a completed pair")
	}
	if err := service.Remove(paired); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(paired.PrivateKeyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("removed private key stat error = %v", err)
	}
	if _, err := store.StackPair(paired.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("removed pair lookup error = %v", err)
	}
}
