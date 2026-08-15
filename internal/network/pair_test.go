package network

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
)

func TestPairReconcileCreatesHostBornWireGuardInManagedNamespace(t *testing.T) {
	store := state.New(t.TempDir())
	now := time.Now().UTC()
	deployment := domain.StackDeployment{ID: "bb000000-0000-4000-8000-000000000001", StackName: "site-a", SourceIdentity: "/site-a/vm.yaml", CreatedAt: now}
	if err := store.AddStackDeployment(deployment); err != nil {
		t.Fatal(err)
	}
	if err := store.AddNetwork(domain.Network{ID: "cc000000-0000-4000-8000-000000000001", Name: "fabric", Bridge: "vmbcc000000", MTU: 1300, Stack: "site-a", CreatedAt: now}); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "private.key")
	privateMaterial := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	if err := os.WriteFile(keyPath, []byte(privateMaterial+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pair := domain.StackPair{
		ID: "bb000000-0000-4000-8000-000000000002", LocalDeploymentID: deployment.ID,
		Role: domain.PairOfferer, PrivateKeyPath: keyPath, PublicKey: "local-public",
		RemotePublicKey: "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=",
		LocalAddress:    "fd6d::/127", RemoteAddress: "fd6d::1/127", ListenPort: 51820,
		RemoteEndpoint: "203.0.113.20:51820", PersistentKeepalive: 25, WireGuardMTU: 1380,
		InterfaceName: "vmpbb000000", State: domain.PairPaired, OperationState: domain.PairReady,
		OfferDigest: "digest", CreatedAt: now, UpdatedAt: now,
		Segments: []domain.PairSegment{{PairID: "bb000000-0000-4000-8000-000000000002", NetworkName: "fabric", SegmentID: "9a8f5d98-7f87-4a75-9f67-dbe3113e2687", VNI: 7700, Port: 4789, MTU: 1300}},
	}
	if err := store.AddStackPair(pair); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{}
	manager := &LinuxManager{
		Store: store, Runner: runner, EffectiveUID: func() int { return 0 },
		LookupExportNamespace: func() (ExportNamespace, bool) { return ExportNamespace{Network: "/proc/fake/ns/net"}, true },
		EnterPairNamespace:    func(context.Context, ExportNamespace, string) (int, error) { return 4242, nil },
	}
	if err := manager.Reconcile(context.Background(), pair); err != nil {
		t.Fatal(err)
	}
	commands := strings.Join(runner.commands, "\n")
	for _, wanted := range []string{"type wireguard", "netns", "wg set", "fd6d::1/128", "203.0.113.20:51820", "persistent-keepalive", "type vxlan", "id \"$6\"", "vmbcc000000", "vmx9a8f5d987f8"} {
		if !strings.Contains(commands, wanted) {
			t.Fatalf("runtime command missing %q:\n%s", wanted, commands)
		}
	}
	if strings.Contains(commands, privateMaterial) {
		t.Fatal("private key material appeared in command arguments")
	}
	updated, err := store.StackPair(pair.ID)
	if err != nil || updated.OperationState != domain.PairReady || updated.NamespacePID != 4242 {
		t.Fatalf("updated pair = %#v, %v", updated, err)
	}
}

func TestPairReconcileCreatesPairNamespaceWithoutVM(t *testing.T) {
	store := state.New(t.TempDir())
	now := time.Now().UTC()
	deployment := domain.StackDeployment{ID: "bb000000-0000-4000-8000-000000000011", StackName: "site-a", SourceIdentity: "/site-a/vm.yaml", CreatedAt: now}
	if err := store.AddStackDeployment(deployment); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "private.key")
	if err := os.WriteFile(keyPath, []byte("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pair := domain.StackPair{
		ID: "bb000000-0000-4000-8000-000000000012", LocalDeploymentID: deployment.ID,
		Role: domain.PairResponder, PrivateKeyPath: keyPath, PublicKey: "local-public",
		RemotePublicKey: "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=",
		LocalAddress:    "fd6d::1/127", RemoteAddress: "fd6d::/127", ListenPort: 51820,
		RemoteEndpoint: "172.16.1.36:51820", PersistentKeepalive: 25, WireGuardMTU: 1380,
		InterfaceName: "vmpbb000000", State: domain.PairPaired, OperationState: domain.PairReady,
		OfferDigest: "digest", CreatedAt: now, UpdatedAt: now,
	}
	if err := store.AddStackPair(pair); err != nil {
		t.Fatal(err)
	}
	started := false
	manager := &LinuxManager{
		Store: store, Runner: &recordingRunner{}, EffectiveUID: func() int { return 0 },
		LookupExportNamespace: func() (ExportNamespace, bool) { return ExportNamespace{}, false },
		StartPairNamespace: func(_ context.Context, pairID string) (int, error) {
			started = pairID == pair.ID
			return 4343, nil
		},
	}
	if err := manager.Reconcile(context.Background(), pair); err != nil {
		t.Fatal(err)
	}
	updated, err := store.StackPair(pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !started || updated.NamespacePID != 4343 || updated.OperationState != domain.PairReady || updated.ListenPort != 0 {
		t.Fatalf("pair namespace was not retained: started=%t pair=%#v", started, updated)
	}
}

func TestPairReconcileRequiresExplicitHostPrivilege(t *testing.T) {
	manager := &LinuxManager{EffectiveUID: func() int { return 1000 }}
	err := manager.Reconcile(context.Background(), domain.StackPair{State: domain.PairPaired, RemotePublicKey: "peer"})
	if err == nil || !strings.Contains(err.Error(), "sudo") {
		t.Fatalf("Reconcile error = %v", err)
	}
}

func TestPairRemovalErrorHidesRawCommandAndProvidesAction(t *testing.T) {
	manager := &LinuxManager{Store: state.New("/var/lib/vm-test")}
	err := manager.pairRemovalError(domain.StackPair{
		ID: "627be640-aea0-4b29-a94a-bc536e93a385", InterfaceName: "vmp627be640",
	}, errors.New("sh -eu -c leaked implementation details"))
	want := "could not remove network pair runtime\n" +
		"  pair: 627be640-aea0-4b29-a94a-bc536e93a385\n" +
		"  interface: vmp627be640\n" +
		"  hint: run `vm --state-dir \"/var/lib/vm-test\" network pair inspect 627be640-aea0-4b29-a94a-bc536e93a385` and retry removal"
	if err.Error() != want {
		t.Fatalf("removal error = %q, want %q", err.Error(), want)
	}
	if !errors.Is(err, errors.Unwrap(err)) || strings.Contains(err.Error(), "sh -eu") {
		t.Fatalf("removal error did not preserve and hide cause: %q", err)
	}
}

func TestPairReconcilePortCollisionHidesRawCommandAndProvidesAction(t *testing.T) {
	manager := &LinuxManager{Store: state.New("/var/lib/vm-test")}
	pair := domain.StackPair{
		ID: "df09da05-1673-4605-b416-a33c2d78f2c5", InterfaceName: "vmpdf09da05", ListenPort: 51820,
	}
	err := manager.pairReconcileError(pair, errors.New("sh -eu -c leaked script: Unable to modify interface: Address already in use"))
	want := "could not reconcile WireGuard pair\n" +
		"  pair: df09da05-1673-4605-b416-a33c2d78f2c5\n" +
		"  interface: vmpdf09da05\n" +
		"  listen port: 51820\n" +
		"  hint: recreate the pair with an unused port in the advertised endpoint"
	if err.Error() != want {
		t.Fatalf("reconcile error = %q, want %q", err.Error(), want)
	}
}
