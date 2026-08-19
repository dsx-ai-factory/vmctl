package stack

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/machinespec"
	"github.com/awrenn/vm/internal/state"
)

type recordingRuntime struct{ events []string }

func (r *recordingRuntime) CreateNetwork(_ context.Context, network domain.Network) error {
	r.events = append(r.events, "create-network:"+network.Name)
	return nil
}
func (r *recordingRuntime) CreateMachine(_ context.Context, machine ResolvedMachine) (domain.Machine, error) {
	r.events = append(r.events, "create-machine:"+machine.Spec.Name)
	return domain.Machine{ID: machine.Spec.ID, Name: machine.Spec.Name}, nil
}
func (r *recordingRuntime) StartMachine(_ context.Context, target string, _ bool) (domain.Machine, error) {
	r.events = append(r.events, "start:"+target)
	return domain.Machine{ID: target}, nil
}
func (r *recordingRuntime) WaitMachineReady(_ context.Context, target, _ string) error {
	r.events = append(r.events, "wait:"+target)
	return nil
}
func (r *recordingRuntime) StopMachine(_ context.Context, target string) (domain.Machine, error) {
	r.events = append(r.events, "stop:"+target)
	return domain.Machine{ID: target}, nil
}
func (r *recordingRuntime) KillMachine(_ context.Context, target string) (domain.Machine, error) {
	r.events = append(r.events, "kill:"+target)
	return domain.Machine{ID: target}, nil
}
func (r *recordingRuntime) DestroyMachine(_ context.Context, target string) (domain.Machine, error) {
	r.events = append(r.events, "destroy-machine:"+target)
	return domain.Machine{ID: target}, nil
}
func (r *recordingRuntime) DestroyNetwork(_ context.Context, network domain.Network, _ DownOptions) error {
	r.events = append(r.events, "destroy-network:"+network.Name)
	return nil
}
func (r *recordingRuntime) InspectNetworkExports(_ context.Context, config Config) error {
	r.events = append(r.events, "inspect-exports:"+config.Name)
	return nil
}

func TestStackUpCreatesResourcesInOrder(t *testing.T) {
	store := state.MustNew(t.TempDir())
	runtime := &recordingRuntime{}
	service := deterministicStackService(store, runtime, "network-id", "machine-id")
	config := Config{
		Name: "demo", Source: "/work/vm.yaml",
		Networks: map[string]NetworkConfig{"lab": {MTU: 1500}},
		VMs:      map[string]VMConfig{"node": {NICs: []NICConfig{{Network: "lab"}}}},
	}
	targets, err := service.ResolveUp(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	resolved := resolvedStackMachine("machine-id", "node", "demo", "sensitive-value")
	request := UpRequest{Config: config, Machines: map[string]ResolvedMachine{"node": resolved}}
	if _, err := service.Up(t.Context(), config, targets, request); err != nil {
		t.Fatal(err)
	}
	want := []string{"create-network:lab", "create-machine:node", "inspect-exports:demo"}
	if !reflect.DeepEqual(runtime.events, want) {
		t.Fatalf("events = %#v, want %#v", runtime.events, want)
	}
}

func TestStackUpRejectsMachineDriftBeforeCreatingNetwork(t *testing.T) {
	store := state.MustNew(t.TempDir())
	existing := domain.Machine{
		ID: "machine-id", Name: "node", Stack: "demo", State: domain.MachineStopped,
		Image: "base",
	}
	if err := store.Add(t.Context(), existing); err != nil {
		t.Fatal(err)
	}
	runtime := &recordingRuntime{}
	service := deterministicStackService(store, runtime, "network-id")
	config := Config{
		Name:     "demo",
		Networks: map[string]NetworkConfig{"lab": {MTU: 1500}},
		VMs:      map[string]VMConfig{"node": {NICs: []NICConfig{{Network: "lab"}}}},
	}
	targets, err := service.ResolveUp(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	resolved := resolvedStackMachine("machine-id", "node", "demo", "")
	resolved.Spec.Image.Tag = "changed"
	_, err = service.Up(t.Context(), config, targets, UpRequest{Config: config, Machines: map[string]ResolvedMachine{"node": resolved}})
	if err == nil || !strings.Contains(err.Error(), "stack machine configuration changed") {
		t.Fatalf("Up error = %v", err)
	}
	if len(runtime.events) != 0 {
		t.Fatalf("failed operation caused runtime effects: %#v", runtime.events)
	}
	if networks, listErr := store.ListNetworks(t.Context()); listErr != nil || len(networks) != 0 {
		t.Fatalf("networks after failed operation = %#v, %v", networks, listErr)
	}
}

func TestStackUpRejectsInconsistentResolvedInputBeforeCreatingNetwork(t *testing.T) {
	store := state.MustNew(t.TempDir())
	runtime := &recordingRuntime{}
	service := deterministicStackService(store, runtime, "network-id", "machine-id")
	config := Config{
		Name:     "demo",
		Networks: map[string]NetworkConfig{"lab": {MTU: 1500}},
		VMs:      map[string]VMConfig{"node": {NICs: []NICConfig{{Network: "lab"}}}},
	}
	targets, err := service.ResolveUp(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	request := UpRequest{Config: config, Machines: map[string]ResolvedMachine{
		"node": resolvedStackMachine("machine-id", "node", "demo", ""),
	}}
	change, err := service.resolveUpActions(config, targets, request)
	if err != nil {
		t.Fatal(err)
	}
	delete(request.Machines, "node")
	if _, err := service.executeUp(t.Context(), change, request); err == nil {
		t.Fatal("executeUp unexpectedly succeeded")
	}
	if len(runtime.events) != 0 {
		t.Fatalf("invalid resolved input caused effects: %#v", runtime.events)
	}
}

func TestStackUpRejectsConcurrentMachineBeforeCreatingNetwork(t *testing.T) {
	store := state.MustNew(t.TempDir())
	runtime := &recordingRuntime{}
	service := deterministicStackService(store, runtime, "network-id", "machine-id")
	config := Config{
		Name:     "demo",
		Networks: map[string]NetworkConfig{"lab": {MTU: 1500}},
		VMs:      map[string]VMConfig{"node": {NICs: []NICConfig{{Network: "lab"}}}},
	}
	targets, err := service.ResolveUp(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	request := UpRequest{Config: config, Machines: map[string]ResolvedMachine{
		"node": resolvedStackMachine("machine-id", "node", "demo", ""),
	}}
	change, err := service.resolveUpActions(config, targets, request)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Add(t.Context(), domain.Machine{ID: "concurrent-id", Name: "node", Stack: "other", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}

	if _, err := service.executeUp(t.Context(), change, request); !errors.Is(err, ErrStackChanged) {
		t.Fatalf("executeUp error = %v, want ErrStackChanged", err)
	}
	if len(runtime.events) != 0 {
		t.Fatalf("concurrent change caused runtime effects: %#v", runtime.events)
	}
	if networks, err := store.ListNetworks(t.Context()); err != nil || len(networks) != 0 {
		t.Fatalf("networks after rejected operation = %#v, %v", networks, err)
	}
}

func TestStackUpRejectsConcurrentLaterNetworkBeforeCreatingEarlierNetwork(t *testing.T) {
	store := state.MustNew(t.TempDir())
	runtime := &recordingRuntime{}
	service := deterministicStackService(store, runtime, "a-id", "b-id")
	config := Config{
		Name: "demo",
		Networks: map[string]NetworkConfig{
			"a": {MTU: 1500},
			"b": {MTU: 1500},
		},
	}
	targets, err := service.ResolveUp(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	request := UpRequest{Config: config, Machines: map[string]ResolvedMachine{}}
	change, err := service.resolveUpActions(config, targets, request)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AddNetwork(t.Context(), domain.Network{ID: "concurrent-id", Name: "b", Stack: "other", MTU: 1500}); err != nil {
		t.Fatal(err)
	}

	if _, err := service.executeUp(t.Context(), change, request); !errors.Is(err, ErrStackChanged) {
		t.Fatalf("executeUp error = %v, want ErrStackChanged", err)
	}
	if len(runtime.events) != 0 {
		t.Fatalf("concurrent network caused runtime effects: %#v", runtime.events)
	}
	if _, err := store.ResolveNetwork(t.Context(), "a"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("earlier network lookup error = %v, want not found", err)
	}
}

func TestStackStopValidatesAllOwnershipBeforeStoppingMachine(t *testing.T) {
	store := state.MustNew(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "first-id", Name: "first", Stack: "other", State: domain.MachineRunning},
		{ID: "second-id", Name: "second", Stack: "demo", State: domain.MachineRunning},
	} {
		if err := store.Add(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
	}
	runtime := &recordingRuntime{}
	service := NewStackService(store, runtime)
	config := Config{Name: "demo", VMs: map[string]VMConfig{
		"first": {}, "second": {DependsOn: []string{"first"}},
	}}
	_, err := service.Stop(t.Context(), config, nil)
	if err == nil || !strings.Contains(err.Error(), "machine is owned by another stack") {
		t.Fatalf("Stop error = %v", err)
	}
	if len(runtime.events) != 0 {
		t.Fatalf("ownership failure stopped a machine: %#v", runtime.events)
	}
}

func TestStackStopRechecksEverySelectedMachineBeforeStopping(t *testing.T) {
	store := state.MustNew(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "first-id", Name: "first", Stack: "demo", State: domain.MachineRunning},
		{ID: "second-id", Name: "second", Stack: "demo", State: domain.MachineStopped},
	} {
		if err := store.Add(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
	}
	runtime := &recordingRuntime{}
	service := NewStackService(store, runtime)
	config := Config{Name: "demo", VMs: map[string]VMConfig{
		"first": {}, "second": {DependsOn: []string{"first"}},
	}}
	change, err := service.resolveStopActions(t.Context(), config, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(t.Context(), "second", func(machine *domain.Machine) error {
		machine.State = domain.MachineRunning
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	_, err = service.executeStop(t.Context(), change)
	if !errors.Is(err, ErrStackChanged) {
		t.Fatalf("executeStop error = %v, want ErrStackChanged", err)
	}
	want := "stack changed during the operation\n" +
		"  machine: second\n" +
		"  change: saved identity, ownership, or lifecycle state changed\n" +
		"  hint: inspect the stack and retry the operation"
	if err.Error() != want {
		t.Fatalf("executeStop error = %q, want %q", err, want)
	}
	if len(runtime.events) != 0 {
		t.Fatalf("concurrent change caused runtime effects: %#v", runtime.events)
	}
}

func TestStackDownRejectsNetworkPairBeforeStoppingMachine(t *testing.T) {
	store := state.MustNew(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "lab", Stack: "demo", MTU: 1500}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(t.Context(), domain.Machine{ID: "machine-id", Name: "node", Stack: "demo", State: domain.MachineRunning}); err != nil {
		t.Fatal(err)
	}
	pair := domain.NetworkPair{
		ID: "pair-id", ProtocolVersion: 2, LocalNetworkID: network.ID, Role: domain.PairOfferer,
		PublicKey: "public", LocalAddress: "fd00::/127", RemoteAddress: "fd00::1/127",
		ListenPort: 51820, WireGuardMTU: 1380, InterfaceName: "vmppair",
		ExchangeState: domain.PairOfferPending, ApplyState: domain.PairNotApplied,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := store.AddNetworkPair(t.Context(), pair); err != nil {
		t.Fatal(err)
	}
	runtime := &recordingRuntime{}
	service := NewStackService(store, runtime)
	_, err := service.Down(t.Context(), Config{
		Name:     "demo",
		Networks: map[string]NetworkConfig{"lab": {MTU: 1500}},
		VMs:      map[string]VMConfig{"node": {}},
	}, DownOptions{})
	if err == nil || !strings.Contains(err.Error(), "network cannot be deleted while it belongs to a pair") {
		t.Fatalf("Down error = %v", err)
	}
	if len(runtime.events) != 0 {
		t.Fatalf("dependency failure mutated runtime: %#v", runtime.events)
	}
}

func TestStackDownRechecksNetworkDependenciesBeforeStoppingMachine(t *testing.T) {
	store := state.MustNew(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "lab", Stack: "demo", MTU: 1500}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(t.Context(), domain.Machine{ID: "machine-id", Name: "node", Stack: "demo", State: domain.MachineRunning}); err != nil {
		t.Fatal(err)
	}
	runtime := &recordingRuntime{}
	service := NewStackService(store, runtime)
	change, err := service.resolveDownActions(t.Context(), Config{
		Name:     "demo",
		Networks: map[string]NetworkConfig{"lab": {MTU: 1500}},
		VMs:      map[string]VMConfig{"node": {}},
	}, DownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	pair := domain.NetworkPair{
		ID: "pair-id", ProtocolVersion: 2, LocalNetworkID: network.ID, Role: domain.PairOfferer,
		PublicKey: "public", LocalAddress: "fd00::/127", RemoteAddress: "fd00::1/127",
		ListenPort: 51820, WireGuardMTU: 1380, InterfaceName: "vmppair",
		ExchangeState: domain.PairOfferPending, ApplyState: domain.PairNotApplied,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := store.AddNetworkPair(t.Context(), pair); err != nil {
		t.Fatal(err)
	}

	if _, err := service.executeDown(t.Context(), change); err == nil || !strings.Contains(err.Error(), "network cannot be deleted while it belongs to a pair") {
		t.Fatalf("executeDown error = %v", err)
	}
	if len(runtime.events) != 0 {
		t.Fatalf("concurrent dependency caused runtime effects: %#v", runtime.events)
	}
}

func TestStackDownRemoveOrphansRejectsConcurrentOwnedResource(t *testing.T) {
	store := state.MustNew(t.TempDir())
	if err := store.Add(t.Context(), domain.Machine{ID: "current-id", Name: "current", Stack: "demo", State: domain.MachineRunning}); err != nil {
		t.Fatal(err)
	}
	runtime := &recordingRuntime{}
	service := NewStackService(store, runtime)
	config := Config{Name: "demo", VMs: map[string]VMConfig{"current": {}}}
	change, err := service.resolveDownActions(t.Context(), config, DownOptions{RemoveOrphans: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Add(t.Context(), domain.Machine{ID: "late-id", Name: "late", Stack: "demo", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}

	if _, err := service.executeDown(t.Context(), change); !errors.Is(err, ErrStackChanged) {
		t.Fatalf("executeDown error = %v, want ErrStackChanged", err)
	}
	if len(runtime.events) != 0 {
		t.Fatalf("concurrent resource caused runtime effects: %#v", runtime.events)
	}
}

func TestStackDownUsesReverseDependencyAndNetworkNameOrder(t *testing.T) {
	store := state.MustNew(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "first-id", Name: "first", Stack: "demo", State: domain.MachineRunning},
		{ID: "second-id", Name: "second", Stack: "demo", State: domain.MachineRunning},
	} {
		if err := store.Add(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
	}
	for _, network := range []domain.Network{
		{ID: "a-id", Name: "a", Stack: "demo", MTU: 1500},
		{ID: "z-id", Name: "z", Stack: "demo", MTU: 1500},
	} {
		if err := store.AddNetwork(t.Context(), network); err != nil {
			t.Fatal(err)
		}
	}
	runtime := &recordingRuntime{}
	service := NewStackService(store, runtime)
	config := Config{Name: "demo", VMs: map[string]VMConfig{
		"first": {}, "second": {DependsOn: []string{"first"}},
	}, Networks: map[string]NetworkConfig{"a": {MTU: 1500}, "z": {MTU: 1500}}}
	if _, err := service.Down(t.Context(), config, DownOptions{}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"stop:second-id", "stop:first-id",
		"destroy-machine:second-id", "destroy-machine:first-id",
		"destroy-network:z", "destroy-network:a",
	}
	if !reflect.DeepEqual(runtime.events, want) {
		t.Fatalf("events = %#v, want %#v", runtime.events, want)
	}
}

func TestStackDownRetainsOwnedResourcesMissingFromManifestByDefault(t *testing.T) {
	store := state.MustNew(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "current-id", Name: "current", Stack: "demo", State: domain.MachineRunning},
		{ID: "retired-id", Name: "retired", Stack: "demo", State: domain.MachineRunning},
	} {
		if err := store.Add(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
	}
	for _, network := range []domain.Network{
		{ID: "active-id", Name: "active", Stack: "demo", MTU: 1500},
		{ID: "retired-network-id", Name: "retired-network", Stack: "demo", MTU: 1500},
	} {
		if err := store.AddNetwork(t.Context(), network); err != nil {
			t.Fatal(err)
		}
	}
	runtime := &recordingRuntime{}
	service := NewStackService(store, runtime)
	config := Config{
		Name:     "demo",
		Networks: map[string]NetworkConfig{"active": {MTU: 1500}},
		VMs:      map[string]VMConfig{"current": {}},
	}

	result, err := service.Down(t.Context(), config, DownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"stop:current-id", "destroy-machine:current-id", "destroy-network:active"}
	if !reflect.DeepEqual(runtime.events, want) {
		t.Fatalf("events = %#v, want declared resources only %#v", runtime.events, want)
	}
	if want := []string{"retired"}; !reflect.DeepEqual(result.OrphanMachines, want) {
		t.Fatalf("orphan machines = %#v, want %#v", result.OrphanMachines, want)
	}
	if want := []string{"retired-network"}; !reflect.DeepEqual(result.OrphanNetworks, want) {
		t.Fatalf("orphan networks = %#v, want %#v", result.OrphanNetworks, want)
	}
}

func TestStackDownRemoveOrphansIncludesOwnedResourcesMissingFromManifest(t *testing.T) {
	store := state.MustNew(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "current-id", Name: "current", Stack: "demo", State: domain.MachineRunning},
		{ID: "retired-id", Name: "retired", Stack: "demo", State: domain.MachineRunning},
	} {
		if err := store.Add(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
	}
	for _, network := range []domain.Network{
		{ID: "active-id", Name: "active", Stack: "demo", MTU: 1500},
		{ID: "retired-network-id", Name: "retired-network", Stack: "demo", MTU: 1500},
	} {
		if err := store.AddNetwork(t.Context(), network); err != nil {
			t.Fatal(err)
		}
	}
	runtime := &recordingRuntime{}
	service := NewStackService(store, runtime)
	config := Config{
		Name:     "demo",
		Networks: map[string]NetworkConfig{"active": {MTU: 1500}},
		VMs:      map[string]VMConfig{"current": {}},
	}

	result, err := service.Down(t.Context(), config, DownOptions{RemoveOrphans: true})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{
		"stop:current-id", "stop:retired-id",
		"destroy-machine:current-id", "destroy-machine:retired-id",
		"destroy-network:retired-network", "destroy-network:active",
	}
	if !reflect.DeepEqual(runtime.events, want) {
		t.Fatalf("events = %#v, want complete owned set %#v", runtime.events, want)
	}
	if len(result.OrphanMachines) != 0 || len(result.OrphanNetworks) != 0 {
		t.Fatalf("removed resources reported as orphans: machines=%#v networks=%#v", result.OrphanMachines, result.OrphanNetworks)
	}
}

func TestStackDownExplainsRetainedOrphanNetworkDependency(t *testing.T) {
	store := state.MustNew(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "lab", Stack: "demo", MTU: 1500}
	if err := store.AddNetwork(t.Context(), network); err != nil {
		t.Fatal(err)
	}
	orphan := domain.Machine{
		ID: "orphan-id", Name: "retired", Stack: "demo", State: domain.MachineStopped,
		NICs: []domain.MachineNIC{{NetworkID: network.ID, NetworkName: network.Name}},
	}
	if err := store.Add(t.Context(), orphan); err != nil {
		t.Fatal(err)
	}
	runtime := &recordingRuntime{}
	service := NewStackService(store, runtime)
	config := Config{Name: "demo", Networks: map[string]NetworkConfig{"lab": {MTU: 1500}}}

	_, err := service.Down(t.Context(), config, DownOptions{})
	wantError := "network cannot be deleted while machines use it\n" +
		"  network: lab\n" +
		"  attached machines:\n" +
		"    retired\n" +
		"  retained orphan machines:\n" +
		"    retired\n" +
		"  hint: rerun stack teardown with '--remove-orphans'; detach any remaining listed machines first"
	if err == nil || err.Error() != wantError {
		t.Fatalf("Down error = %q, want %q", err, wantError)
	}
	if len(runtime.events) != 0 {
		t.Fatalf("dependency failure mutated runtime: %#v", runtime.events)
	}

	if _, err := service.Down(t.Context(), config, DownOptions{RemoveOrphans: true}); err != nil {
		t.Fatal(err)
	}
	wantEvents := []string{"destroy-machine:orphan-id", "destroy-network:lab"}
	if !reflect.DeepEqual(runtime.events, wantEvents) {
		t.Fatalf("events = %#v, want explicit orphan removal %#v", runtime.events, wantEvents)
	}
}

func deterministicStackService(store *state.Store, runtime Runtime, ids ...string) StackService {
	service := NewStackService(store, runtime)
	index := 0
	service.NewID = func() (string, error) {
		if index >= len(ids) {
			return "", errors.New("test ID sequence exhausted")
		}
		id := ids[index]
		index++
		return id, nil
	}
	service.Now = func() time.Time { return time.Unix(1, 0).UTC() }
	return service
}

func resolvedStackMachine(id, name, stackName, environmentValue string) ResolvedMachine {
	environment := map[string]string{}
	if environmentValue != "" {
		environment["TOKEN"] = environmentValue
	}
	return ResolvedMachine{
		Spec: machinespec.ResolvedMachineSpec{
			ID: id, Name: name, Stack: stackName,
			Image:       machinespec.ImageIdentity{ID: "image-id", Tag: "base", Hash: "hash"},
			Environment: environment,
		},
		Image: domain.Image{ID: "image-id", Tag: "base", Hash: "hash"},
	}
}
