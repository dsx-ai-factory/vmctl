package cli

import (
	"bytes"
	"context"
	"errors"
	"net/netip"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/pairing"
	"github.com/awrenn/vm/internal/state"
)

type fakePairRuntime struct {
	reconciled  []domain.NetworkPair
	removed     []domain.NetworkPair
	err         error
	observation domain.PairObservation
}

func (r *fakePairRuntime) Reconcile(_ context.Context, pair domain.NetworkPair) error {
	r.reconciled = append(r.reconciled, pair)
	return r.err
}

func (r *fakePairRuntime) Remove(_ context.Context, pair domain.NetworkPair) error {
	r.removed = append(r.removed, pair)
	return nil
}

func (r *fakePairRuntime) ObservePair(_ context.Context, _ domain.NetworkPair) domain.PairObservation {
	if r.observation.Runtime == "" {
		return domain.PairObservation{Runtime: domain.PairRuntimeAbsent, ObservedAt: time.Now().UTC()}
	}
	return r.observation
}

type staticEndpoints []pairing.EndpointCandidate

func (candidates staticEndpoints) Discover(int) ([]pairing.EndpointCandidate, error) {
	return candidates, nil
}

type staticEndpointCheck struct {
	endpoint netip.AddrPort
	err      error
}

func (check *staticEndpointCheck) Check(endpoint netip.AddrPort) error {
	check.endpoint = endpoint
	return check.err
}

func addCLIPairNetwork(t *testing.T, directory, id, name string) {
	t.Helper()
	store := state.New(directory)
	if err := store.AddNetwork(domain.Network{ID: id, Name: name, Bridge: "vmb" + id[:8], MTU: 1300, CreatedAt: time.Now().UTC()}); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestNetworkPairOfflineExchange(t *testing.T) {
	root := t.TempDir()
	offerState, acceptState := filepath.Join(root, "state-a"), filepath.Join(root, "state-b")
	addCLIPairNetwork(t, offerState, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "provisioning")
	addCLIPairNetwork(t, acceptState, "b0598aaf-7e44-4288-b552-09b6c7960ac5", "remote-provisioning")

	var offerOut, offerErr bytes.Buffer
	offerCLI := New(&offerOut, &offerErr)
	offerCLI.Reconciler = nil
	if code := offerCLI.Run([]string{"--state-dir", offerState, "network", "pair", "offer", "-q", "--advertise", "10.0.0.10:51820", "provisioning"}); code != 0 {
		t.Fatalf("offer code = %d, stderr = %q", code, offerErr.String())
	}
	offerToken := strings.TrimSpace(offerOut.String())
	if !strings.HasPrefix(offerToken, pairing.OfferPrefix) || offerErr.Len() != 0 {
		t.Fatalf("quiet offer output = %q, stderr = %q", offerToken, offerErr.String())
	}

	var acceptOut, acceptErr bytes.Buffer
	acceptRuntime := &fakePairRuntime{err: errors.New("permission denied")}
	acceptCLI := New(&acceptOut, &acceptErr)
	acceptCLI.Reconciler, acceptCLI.PairRuntime = nil, acceptRuntime
	if code := acceptCLI.Run([]string{"--state-dir", acceptState, "network", "pair", "accept", "-q", "--yes", "--persistent-keepalive", "25s", "remote-provisioning", offerToken}); code != 0 {
		t.Fatalf("accept code = %d, stderr = %q", code, acceptErr.String())
	}
	responseToken := strings.TrimSpace(acceptOut.String())
	if !strings.HasPrefix(responseToken, pairing.ResponsePrefix) || len(acceptRuntime.reconciled) != 1 {
		t.Fatalf("response = %q, reconciled = %#v", responseToken, acceptRuntime.reconciled)
	}
	if port := acceptRuntime.reconciled[0].ListenPort; port != 0 {
		t.Fatalf("default responder listen port = %d, want automatic", port)
	}
	if !strings.Contains(acceptErr.String(), "warning: network pair") ||
		!strings.Contains(acceptErr.String(), "sudo vm --state-dir") ||
		!strings.Contains(acceptErr.String(), "network pair reconcile") {
		t.Fatalf("accept warning = %q", acceptErr.String())
	}
	var completeOut, completeErr bytes.Buffer
	completeRuntime := &fakePairRuntime{}
	completeCLI := New(&completeOut, &completeErr)
	completeCLI.Reconciler, completeCLI.PairRuntime = nil, completeRuntime
	if code := completeCLI.Run([]string{"--state-dir", offerState, "network", "pair", "complete", "--yes", "provisioning", responseToken}); code != 0 {
		t.Fatalf("complete code = %d, stderr = %q", code, completeErr.String())
	}
	if len(completeRuntime.reconciled) != 1 || completeRuntime.reconciled[0].ExchangeState != domain.PairConfigured {
		t.Fatalf("completed runtime = %#v", completeRuntime.reconciled)
	}

	var listOut, listErr bytes.Buffer
	listCLI := New(&listOut, &listErr)
	listCLI.Reconciler = nil
	listCLI.PairRuntime = &fakePairRuntime{observation: domain.PairObservation{
		Runtime: domain.PairRuntimeReady, LatestHandshake: time.Date(2026, 8, 17, 12, 0, 0, 0, time.UTC), ObservedAt: time.Now().UTC(),
	}}
	if code := listCLI.Run([]string{"--state-dir", offerState, "network", "pair", "list"}); code != 0 {
		t.Fatalf("list code = %d, stderr = %q", code, listErr.String())
	}
	for _, want := range []string{"LOCAL NETWORK", "REMOTE NETWORK", "EXCHANGE", "RUNTIME", "LAST HANDSHAKE", "provisioning", "remote-provisioning", "configured", "ready", "2026-08-17T12:00:00Z"} {
		if !strings.Contains(listOut.String(), want) {
			t.Fatalf("list output missing %q: %q", want, listOut.String())
		}
	}
	if strings.Contains(listOut.String(), "paired") {
		t.Fatalf("list output conflates configuration with connectivity: %q", listOut.String())
	}
	var aliasOut, aliasErr bytes.Buffer
	aliasCLI := New(&aliasOut, &aliasErr)
	aliasCLI.Reconciler = nil
	aliasCLI.PairRuntime = listCLI.PairRuntime
	if code := aliasCLI.Run([]string{"--state-dir", offerState, "network", "pair", "ls"}); code != 0 {
		t.Fatalf("ls code = %d, stderr = %q", code, aliasErr.String())
	}
	if aliasOut.String() != listOut.String() {
		t.Fatalf("ls output = %q, want %q", aliasOut.String(), listOut.String())
	}
}

func TestNetworkPairOfferRequiresExplicitEndpointWhenNonInteractive(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	addCLIPairNetwork(t, stateDir, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "provisioning")
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Reconciler = nil
	c.PairEndpoints = staticEndpoints{{Endpoint: "192.168.1.20:51820", Interface: "eth0", Scope: "private", DefaultRoute: true}}
	code := c.Run([]string{"--state-dir", stateDir, "network", "pair", "offer", "provisioning"})
	want := "vm: advertised endpoint is required\n" +
		"  option: --advertise\n" +
		"  reason: input is non-interactive or quiet mode is enabled\n" +
		"  hint: retry with '--advertise <IP>:51820'\n"
	if code != 2 || stdout.Len() != 0 || stderr.String() != want {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
}

func TestNetworkPairOfferRejectsOccupiedExactEndpoint(t *testing.T) {
	stateDir := filepath.Join(t.TempDir(), "state")
	addCLIPairNetwork(t, stateDir, "3c22cc4d-d96c-4707-b254-4aecbfd9cc3d", "lab")
	var stdout, stderr bytes.Buffer
	check := &staticEndpointCheck{err: syscall.EADDRINUSE}
	c := New(&stdout, &stderr)
	c.Reconciler = nil
	c.PairEndpointCheck = check
	code := c.Run([]string{"--state-dir", stateDir, "network", "pair", "offer", "-q", "--listen-port", "51999", "--advertise", "192.0.2.10:51821", "lab"})
	want := "vm: advertised endpoint is already in use\n" +
		"  advertised endpoint: 192.0.2.10:51821\n" +
		"  check: exact local UDP bind\n" +
		"  hint: choose an unused local address and port for '--advertise'\n"
	if code != 1 || stdout.Len() != 0 || stderr.String() != want {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
	if check.endpoint.String() != "192.0.2.10:51821" {
		t.Fatalf("checked endpoint = %s, want exact advertised endpoint", check.endpoint)
	}
	store := state.New(stateDir)
	pairs, err := store.ListNetworkPairs()
	if err != nil {
		t.Fatal(err)
	}
	if len(pairs) != 0 {
		t.Fatalf("offer saved %d pairs after endpoint conflict", len(pairs))
	}
}

func TestNetworkPairOfferDoesNotAcceptAStackFile(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Reconciler = nil
	code := c.Run([]string{"--state-dir", filepath.Join(t.TempDir(), "state"), "network", "pair", "offer", "-f", "vm.yaml", "lab"})
	if code != 2 || stdout.Len() != 0 || !strings.Contains(stderr.String(), "option is not supported") || !strings.Contains(stderr.String(), "received option: --f") {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
}
