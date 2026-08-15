package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/pairing"
)

type fakePairRuntime struct {
	reconciled []domain.StackPair
	removed    []domain.StackPair
	err        error
}

func (r *fakePairRuntime) Reconcile(_ context.Context, pair domain.StackPair) error {
	r.reconciled = append(r.reconciled, pair)
	return r.err
}

func (r *fakePairRuntime) Remove(_ context.Context, pair domain.StackPair) error {
	r.removed = append(r.removed, pair)
	return nil
}

type staticEndpoints []pairing.EndpointCandidate

func (candidates staticEndpoints) Discover(int) ([]pairing.EndpointCandidate, error) {
	return candidates, nil
}

func writePairStack(t *testing.T, directory, name, network string) string {
	t.Helper()
	if err := os.MkdirAll(directory, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(directory, "vm.yaml")
	data := "name: " + name + "\nnetworks:\n  " + network + ":\n    mtu: 1300\n    cross_node:\n      segment: 9a8f5d98-7f87-4a75-9f67-dbe3113e2687\n      vni: 7700\n"
	if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestNetworkPairOfflineExchange(t *testing.T) {
	root := t.TempDir()
	offerConfig := writePairStack(t, filepath.Join(root, "site-a"), "site-a", "provisioning")
	acceptConfig := writePairStack(t, filepath.Join(root, "site-b"), "site-b", "remote-provisioning")
	offerState, acceptState := filepath.Join(root, "state-a"), filepath.Join(root, "state-b")

	var offerOut, offerErr bytes.Buffer
	offerCLI := New(&offerOut, &offerErr)
	offerCLI.Reconciler = nil
	if code := offerCLI.Run([]string{"--state-dir", offerState, "network", "pair", "offer", "-q", "-f", offerConfig, "--advertise", "203.0.113.10:51820"}); code != 0 {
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
	if code := acceptCLI.Run([]string{"--state-dir", acceptState, "network", "pair", "accept", "-q", "--yes", "-f", acceptConfig, "--persistent-keepalive", "25s", offerToken}); code != 0 {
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
	if code := completeCLI.Run([]string{"--state-dir", offerState, "network", "pair", "complete", "--yes", "-f", offerConfig, responseToken}); code != 0 {
		t.Fatalf("complete code = %d, stderr = %q", code, completeErr.String())
	}
	if len(completeRuntime.reconciled) != 1 || completeRuntime.reconciled[0].State != domain.PairPaired {
		t.Fatalf("completed runtime = %#v", completeRuntime.reconciled)
	}
}

func TestNetworkPairOfferRequiresExplicitEndpointWhenNonInteractive(t *testing.T) {
	config := writePairStack(t, t.TempDir(), "site-a", "provisioning")
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Reconciler = nil
	c.PairEndpoints = staticEndpoints{{Endpoint: "192.168.1.20:51820", Interface: "eth0", Scope: "private", DefaultRoute: true}}
	code := c.Run([]string{"--state-dir", filepath.Join(t.TempDir(), "state"), "network", "pair", "offer", "-f", config})
	want := "vm: advertised endpoint is required\n" +
		"  option: --advertise\n" +
		"  reason: input is non-interactive or quiet mode is enabled\n" +
		"  hint: retry with '--advertise <IP>:51820'\n"
	if code != 2 || stdout.Len() != 0 || stderr.String() != want {
		t.Fatalf("code = %d, stdout = %q, stderr = %q", code, stdout.String(), stderr.String())
	}
}
