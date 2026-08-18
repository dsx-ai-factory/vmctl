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
	"github.com/awrenn/vm/internal/subprocess"
)

func TestPairReconcileCreatesHostBornWireGuardInManagedNamespace(t *testing.T) {
	store := state.New(t.TempDir())
	now := time.Now().UTC()
	network := domain.Network{ID: "cc000000-0000-4000-8000-000000000001", Name: "fabric", Bridge: "vmbcc000000", MTU: 1300, Stack: "site-a", CreatedAt: now}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "private.key")
	privateMaterial := "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA="
	if err := os.WriteFile(keyPath, []byte(privateMaterial+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pair := domain.NetworkPair{
		ID: "bb000000-0000-4000-8000-000000000002", ProtocolVersion: 2, LocalNetworkID: network.ID,
		Role: domain.PairOfferer, PrivateKeyPath: keyPath, PublicKey: "local-public",
		RemotePublicKey: "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=",
		LocalAddress:    "fd6d::/127", RemoteAddress: "fd6d::1/127", ListenPort: 51820,
		RemoteEndpoint: "203.0.113.20:51820", PersistentKeepalive: 25, WireGuardMTU: 1380,
		InterfaceName: "vmpbb000000", ExchangeState: domain.PairConfigured, ApplyState: domain.PairApplied,
		OfferDigest: "digest", CreatedAt: now, UpdatedAt: now,
		Segments: []domain.PairSegment{{PairID: "bb000000-0000-4000-8000-000000000002", NetworkID: network.ID, NetworkName: "fabric", SegmentID: "9a8f5d98-7f87-4a75-9f67-dbe3113e2687", VNI: 7700, Port: 4789, MTU: 1300}},
	}
	if err := store.AddNetworkPair(t.Context(), pair); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{}
	processes := &fakeProcesses{next: 4242}
	manager := &LinuxManager{
		Store: store, Runner: runner, EffectiveUID: func() int { return 0 },
		Processes: processes,
	}
	if err := manager.Reconcile(t.Context(), pair); err != nil {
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
	updated, err := store.NetworkPair(t.Context(), pair.ID)
	if err != nil || updated.ApplyState != domain.PairApplied || updated.NamespacePID != 4242 {
		t.Fatalf("updated pair = %#v, %v", updated, err)
	}
	updatedNetwork, err := store.ResolveNetwork(t.Context(), network.ID)
	if err != nil || updatedNetwork.NamespacePID != 4242 || len(processes.startedOwners) != 1 || processes.startedOwners[0] != network.ID {
		t.Fatalf("network namespace = %#v, owners=%#v, err=%v", updatedNetwork, processes.startedOwners, err)
	}
}

func TestPairReconcileCreatesPairNamespaceWithoutVM(t *testing.T) {
	store := state.New(t.TempDir())
	now := time.Now().UTC()
	network := domain.Network{ID: "cc000000-0000-4000-8000-000000000011", Name: "fabric", Bridge: "vmbcc000001", MTU: 1300, CreatedAt: now}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	keyPath := filepath.Join(t.TempDir(), "private.key")
	if err := os.WriteFile(keyPath, []byte("AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA=\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	pair := domain.NetworkPair{
		ID: "bb000000-0000-4000-8000-000000000012", ProtocolVersion: 2, LocalNetworkID: network.ID,
		Role: domain.PairResponder, PrivateKeyPath: keyPath, PublicKey: "local-public",
		RemotePublicKey: "BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBB=",
		LocalAddress:    "fd6d::1/127", RemoteAddress: "fd6d::/127", ListenPort: 51820,
		RemoteEndpoint: "172.16.1.36:51820", PersistentKeepalive: 25, WireGuardMTU: 1380,
		InterfaceName: "vmpbb000000", ExchangeState: domain.PairConfigured, ApplyState: domain.PairApplied,
		OfferDigest: "digest", Segments: []domain.PairSegment{{PairID: "bb000000-0000-4000-8000-000000000012", NetworkID: network.ID, NetworkName: "fabric", SegmentID: "bb000000-0000-4000-8000-000000000012", VNI: 7700, Port: 4789, MTU: 1300}}, CreatedAt: now, UpdatedAt: now,
	}
	if err := store.AddNetworkPair(t.Context(), pair); err != nil {
		t.Fatal(err)
	}
	processes := &fakeProcesses{next: 4343}
	manager := &LinuxManager{
		Store: store, Runner: &recordingRunner{}, EffectiveUID: func() int { return 0 },
		Processes: processes,
	}
	if err := manager.Reconcile(t.Context(), pair); err != nil {
		t.Fatal(err)
	}
	updated, err := store.NetworkPair(t.Context(), pair.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(processes.startedOwners) != 1 || processes.startedOwners[0] != network.ID || updated.NamespacePID != 4343 || updated.ApplyState != domain.PairApplied || updated.ListenPort != 0 {
		t.Fatalf("pair namespace was not retained: owners=%#v pair=%#v", processes.startedOwners, updated)
	}
}

func TestPairReconcileRequiresExplicitHostPrivilege(t *testing.T) {
	manager := &LinuxManager{EffectiveUID: func() int { return 1000 }}
	err := manager.Reconcile(t.Context(), domain.NetworkPair{ExchangeState: domain.PairConfigured, RemotePublicKey: "peer"})
	if err == nil || !strings.Contains(err.Error(), "sudo") {
		t.Fatalf("Reconcile error = %v", err)
	}
}

func TestPairObservationSeparatesRuntimeFromHandshakeAndTraffic(t *testing.T) {
	store := state.New(t.TempDir())
	network := domain.Network{ID: "cc000000-0000-4000-8000-000000000021", Name: "lab", Bridge: "vmbcc000002", MTU: 1300, NamespacePID: 4242, CreatedAt: time.Now().UTC()}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	pair := domain.NetworkPair{
		ID: "bb000000-0000-4000-8000-000000000022", ProtocolVersion: 2, LocalNetworkID: network.ID,
		RemotePublicKey: "remote-public", LocalAddress: "fd6d::/127", RemoteAddress: "fd6d::1/127",
		WireGuardMTU: 1380, InterfaceName: "vmpbb000002", NamespacePID: 4242,
		ExchangeState: domain.PairConfigured,
		Segments: []domain.PairSegment{{PairID: "bb000000-0000-4000-8000-000000000022", NetworkID: network.ID,
			NetworkName: "lab", SegmentID: "bb000000-0000-4000-8000-000000000022", VNI: 7700, Port: 4789, MTU: 1300}},
	}
	manager := &LinuxManager{
		Store:              store,
		Processes:          &fakeProcesses{alive: map[int]bool{4242: true}},
		PairProcessAlive:   func(int) bool { return true },
		NetworkAnchorOwned: func(int, string) bool { return true },
		PairOutput: func(_ context.Context, name string, args ...string) ([]byte, error) {
			if name != "nsenter" || !strings.Contains(strings.Join(args, " "), network.Bridge) {
				t.Fatalf("observation command = %s %v", name, args)
			}
			return []byte("ready\t\t10.0.0.20:51820\t1786982400\t1234\t5678\n"), nil
		},
	}
	observation := manager.ObservePair(t.Context(), pair)
	if observation.Runtime != domain.PairRuntimeReady || observation.LatestHandshake.IsZero() ||
		observation.ReceivedBytes != 1234 || observation.TransmittedBytes != 5678 ||
		observation.ObservedEndpoint != "10.0.0.20:51820" {
		t.Fatalf("observation = %#v", observation)
	}
}

func TestPairObservationDoesNotTreatSavedApplyAsRuntime(t *testing.T) {
	store := state.New(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "lab", Bridge: "vmblab", MTU: 1500, NamespacePID: 4242}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	manager := &LinuxManager{Store: store, Processes: &fakeProcesses{}, PairProcessAlive: func(int) bool { return false }}
	observation := manager.ObservePair(t.Context(), domain.NetworkPair{
		ID: "bb000000-0000-4000-8000-000000000023", ProtocolVersion: 2, LocalNetworkID: "network-id",
		ExchangeState: domain.PairConfigured, ApplyState: domain.PairApplied, NamespacePID: 4242,
		Segments: []domain.PairSegment{{NetworkName: "lab"}},
	})
	if observation.Runtime != domain.PairRuntimeAbsent || observation.Detail != "pair namespace is absent" {
		t.Fatalf("observation = %#v", observation)
	}
}

func TestPairRemovalRetainsNamespaceUsedByMachine(t *testing.T) {
	store := state.New(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "lab", Bridge: "vmblab", MTU: 1500, NamespacePID: 4242}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(t.Context(), domain.Machine{
		ID: "machine-id", Name: "node", State: domain.MachineRunning,
		Runtime: &domain.Runtime{NICs: []domain.RuntimeNIC{{NetworkID: network.ID, Tap: "vmttest", NamespacePID: 4242}}},
	}); err != nil {
		t.Fatal(err)
	}
	processes := &fakeProcesses{alive: map[int]bool{4242: true}}
	manager := &LinuxManager{
		Store: store, Runner: &recordingRunner{}, Processes: processes, EffectiveUID: func() int { return 0 },
		NetworkAnchorOwned: func(int, string) bool { return true },
	}
	pair := domain.NetworkPair{ID: "pair-id", LocalNetworkID: network.ID, NamespacePID: 4242, InterfaceName: "vmppair"}
	if err := manager.Remove(t.Context(), pair); err != nil {
		t.Fatal(err)
	}
	if len(processes.stopped) != 0 {
		t.Fatalf("pair removal stopped machine namespace: %#v", processes.stopped)
	}
	got, err := store.ResolveNetwork(t.Context(), network.ID)
	if err != nil || got.NamespacePID != 4242 {
		t.Fatalf("network after pair removal = %#v, %v", got, err)
	}
}

func TestPairRemovalStopsUnusedNetworkNamespace(t *testing.T) {
	store := state.New(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "lab", Bridge: "vmblab", MTU: 1500, NamespacePID: 4242}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	processes := &fakeProcesses{alive: map[int]bool{4242: true}}
	manager := &LinuxManager{
		Store: store, Runner: &recordingRunner{}, Processes: processes, EffectiveUID: func() int { return 0 },
		NetworkAnchorOwned: func(int, string) bool { return true },
	}
	pair := domain.NetworkPair{ID: "pair-id", LocalNetworkID: network.ID, NamespacePID: 4242, InterfaceName: "vmppair"}
	if err := manager.Remove(t.Context(), pair); err != nil {
		t.Fatal(err)
	}
	if len(processes.stopped) != 1 || processes.stopped[0] != 4242 {
		t.Fatalf("stopped namespace PIDs = %#v", processes.stopped)
	}
	got, err := store.ResolveNetwork(t.Context(), network.ID)
	if err != nil || got.NamespacePID != 0 {
		t.Fatalf("network after pair removal = %#v, %v", got, err)
	}
}

func TestPairRemovalDoesNotEnterReusedNamespacePID(t *testing.T) {
	store := state.New(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "lab", Bridge: "vmblab", MTU: 1500}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	processes := &fakeProcesses{alive: map[int]bool{4242: true}}
	runner := &recordingRunner{}
	manager := &LinuxManager{
		Store: store, Runner: runner, Processes: processes, EffectiveUID: func() int { return 0 },
		NetworkAnchorOwned: func(int, string) bool { return false },
	}
	pair := domain.NetworkPair{ID: "pair-id", LocalNetworkID: network.ID, NamespacePID: 4242, InterfaceName: "vmppair"}
	if err := manager.Remove(t.Context(), pair); err != nil {
		t.Fatal(err)
	}
	commands := strings.Join(runner.commands, "\n")
	if strings.Contains(commands, "sh 4242") || len(processes.stopped) != 0 {
		t.Fatalf("foreign PID was targeted: commands=%q stopped=%#v", commands, processes.stopped)
	}
}

func TestPairRemovalErrorHidesRawCommandAndProvidesAction(t *testing.T) {
	manager := &LinuxManager{Store: state.New("/var/lib/vm-test")}
	err := manager.pairRemovalError(domain.NetworkPair{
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
	pair := domain.NetworkPair{
		ID: "df09da05-1673-4605-b416-a33c2d78f2c5", InterfaceName: "vmpdf09da05", ListenPort: 51820,
	}
	cause := &subprocess.Failure{Err: errors.New("exit status 1"), Output: "Unable to modify interface: Address already in use\n"}
	err := manager.pairReconcileError(pair, cause)
	want := "could not reconcile WireGuard pair\n" +
		"  pair: df09da05-1673-4605-b416-a33c2d78f2c5\n" +
		"  interface: vmpdf09da05\n" +
		"  listen port: 51820\n" +
		"  reason: UDP listen port is already in use\n" +
		"  hint: remove the pair on both hosts, then create a new offer with an unused '--listen-port' and an '--advertise' endpoint routed to it"
	if err.Error() != want {
		t.Fatalf("reconcile error = %q, want %q", err.Error(), want)
	}
	if !errors.Is(err, cause) || strings.Contains(err.Error(), "Unable to modify interface") {
		t.Fatalf("reconcile error did not preserve and hide cause: %q", err)
	}
}

func TestPairReconcileRetryRetainsRequiredPrivilege(t *testing.T) {
	manager := &LinuxManager{Store: state.New("/var/lib/vm-test")}
	pair := domain.NetworkPair{
		ID: "df09da05-1673-4605-b416-a33c2d78f2c5", InterfaceName: "vmpdf09da05", ListenPort: 51821,
	}
	err := manager.pairReconcileError(pair, &subprocess.Failure{Err: errors.New("exit status 1"), Output: "another failure\n"})
	want := "could not reconcile WireGuard pair\n" +
		"  pair: df09da05-1673-4605-b416-a33c2d78f2c5\n" +
		"  interface: vmpdf09da05\n" +
		"  listen port: 51821\n" +
		"  hint: retry with `sudo vm --state-dir \"/var/lib/vm-test\" network pair reconcile df09da05-1673-4605-b416-a33c2d78f2c5`"
	if err.Error() != want {
		t.Fatalf("reconcile error = %q, want %q", err.Error(), want)
	}
}
