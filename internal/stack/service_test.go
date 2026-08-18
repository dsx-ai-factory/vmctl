package stack

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/machinespec"
	"github.com/awrenn/vm/internal/mutation"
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

func TestStackUpPlanExposesSharedViewWithoutResolvedEnvironment(t *testing.T) {
	store := state.New(t.TempDir())
	runtime := &recordingRuntime{}
	service := deterministicStackService(store, runtime, "network-id", "machine-id")
	config := Config{
		Name: "demo", Source: "/work/vm.yaml",
		Networks: map[string]NetworkConfig{"lab": {MTU: 1500}},
		VMs:      map[string]VMConfig{"node": {NICs: []NICConfig{{Network: "lab"}}}},
	}
	targets, err := service.ResolveUp(config)
	if err != nil {
		t.Fatal(err)
	}
	resolved := resolvedStackMachine("machine-id", "node", "demo", "sensitive-stack-plan-value")
	request := UpRequest{Config: config, Machines: map[string]ResolvedMachine{"node": resolved}}
	plan, err := service.PlanUp(config, targets, request)
	if err != nil {
		t.Fatal(err)
	}

	var shared mutation.Plan = plan
	if shared.Resource() != (mutation.ResourceRef{Kind: mutation.ResourceStack, ID: "demo"}) {
		t.Fatalf("resource = %#v", shared.Resource())
	}
	wantSteps := []mutation.Step{StepCreateNetwork, StepCreateMachine, StepInspectNetworkExport}
	if !reflect.DeepEqual(shared.Steps(), wantSteps) {
		t.Fatalf("steps = %#v, want %#v", shared.Steps(), wantSteps)
	}
	if strings.Contains(fmt.Sprintf("%#v", plan), "sensitive-stack-plan-value") {
		t.Fatal("stack plan retained a resolved guest environment value")
	}
	steps := plan.Steps()
	steps[0] = StepDestroyNetwork
	networks := plan.NetworkActions()
	networks[0].Action = ActionDestroy
	machines := plan.MachineActions()
	machines[0].Action = ActionDestroy
	if !reflect.DeepEqual(plan.Steps(), wantSteps) || plan.NetworkActions()[0].Action != ActionCreate || plan.MachineActions()[0].Action != ActionCreate {
		t.Fatal("stack plan accessors exposed mutable internal slices")
	}
	if len(runtime.events) != 0 {
		t.Fatalf("planning caused runtime effects: %#v", runtime.events)
	}
}

func TestPlanUpRejectsLaterMachineDriftBeforeCreatingNetwork(t *testing.T) {
	store := state.New(t.TempDir())
	existing := domain.Machine{
		ID: "machine-id", Name: "node", Stack: "demo", State: domain.MachineStopped,
		Image: "base",
	}
	if err := store.Add(existing); err != nil {
		t.Fatal(err)
	}
	runtime := &recordingRuntime{}
	service := deterministicStackService(store, runtime, "network-id")
	config := Config{
		Name:     "demo",
		Networks: map[string]NetworkConfig{"lab": {MTU: 1500}},
		VMs:      map[string]VMConfig{"node": {NICs: []NICConfig{{Network: "lab"}}}},
	}
	targets, err := service.ResolveUp(config)
	if err != nil {
		t.Fatal(err)
	}
	resolved := resolvedStackMachine("machine-id", "node", "demo", "")
	resolved.Spec.Image.Tag = "changed"
	_, err = service.PlanUp(config, targets, UpRequest{Config: config, Machines: map[string]ResolvedMachine{"node": resolved}})
	if err == nil || !strings.Contains(err.Error(), "stack machine configuration changed") {
		t.Fatalf("PlanUp error = %v", err)
	}
	if len(runtime.events) != 0 {
		t.Fatalf("failed planning caused runtime effects: %#v", runtime.events)
	}
	if networks, listErr := store.ListNetworks(); listErr != nil || len(networks) != 0 {
		t.Fatalf("networks after failed plan = %#v, %v", networks, listErr)
	}
}

func TestApplyUpRejectsChangedRequestBeforeCreatingNetwork(t *testing.T) {
	store := state.New(t.TempDir())
	runtime := &recordingRuntime{}
	service := deterministicStackService(store, runtime, "network-id", "machine-id")
	config := Config{
		Name:     "demo",
		Networks: map[string]NetworkConfig{"lab": {MTU: 1500}},
		VMs:      map[string]VMConfig{"node": {NICs: []NICConfig{{Network: "lab"}}}},
	}
	targets, err := service.ResolveUp(config)
	if err != nil {
		t.Fatal(err)
	}
	request := UpRequest{Config: config, Machines: map[string]ResolvedMachine{
		"node": resolvedStackMachine("machine-id", "node", "demo", ""),
	}}
	plan, err := service.PlanUp(config, targets, request)
	if err != nil {
		t.Fatal(err)
	}
	delete(request.Machines, "node")
	if _, err := service.ApplyUp(context.Background(), plan, request); !errors.Is(err, ErrInvalidPlan) {
		t.Fatalf("ApplyUp error = %v, want ErrInvalidPlan", err)
	}
	if len(runtime.events) != 0 {
		t.Fatalf("invalid apply request caused effects: %#v", runtime.events)
	}
}

func TestPlanStopValidatesAllOwnershipBeforeStoppingMachine(t *testing.T) {
	store := state.New(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "first-id", Name: "first", Stack: "other", State: domain.MachineRunning},
		{ID: "second-id", Name: "second", Stack: "demo", State: domain.MachineRunning},
	} {
		if err := store.Add(machine); err != nil {
			t.Fatal(err)
		}
	}
	runtime := &recordingRuntime{}
	service := NewStackService(store, runtime)
	config := Config{Name: "demo", VMs: map[string]VMConfig{
		"first": {}, "second": {DependsOn: []string{"first"}},
	}}
	_, err := service.PlanStop(config, nil)
	if err == nil || !strings.Contains(err.Error(), "machine is owned by another stack") {
		t.Fatalf("PlanStop error = %v", err)
	}
	if len(runtime.events) != 0 {
		t.Fatalf("ownership failure stopped a machine: %#v", runtime.events)
	}
}

func TestPlanDownRejectsNetworkPairBeforeStoppingMachine(t *testing.T) {
	store := state.New(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "lab", Stack: "demo", MTU: 1500}
	if err := store.AddNetwork(network); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(domain.Machine{ID: "machine-id", Name: "node", Stack: "demo", State: domain.MachineRunning}); err != nil {
		t.Fatal(err)
	}
	pair := domain.NetworkPair{
		ID: "pair-id", ProtocolVersion: 2, LocalNetworkID: network.ID, Role: domain.PairOfferer,
		PublicKey: "public", LocalAddress: "fd00::/127", RemoteAddress: "fd00::1/127",
		ListenPort: 51820, WireGuardMTU: 1380, InterfaceName: "vmppair",
		ExchangeState: domain.PairOfferPending, ApplyState: domain.PairNotApplied,
		CreatedAt: time.Now().UTC(), UpdatedAt: time.Now().UTC(),
	}
	if err := store.AddNetworkPair(pair); err != nil {
		t.Fatal(err)
	}
	runtime := &recordingRuntime{}
	service := NewStackService(store, runtime)
	_, err := service.PlanDown(Config{Name: "demo"}, DownOptions{})
	if err == nil || !strings.Contains(err.Error(), "network cannot be deleted while it belongs to a pair") {
		t.Fatalf("PlanDown error = %v", err)
	}
	if len(runtime.events) != 0 {
		t.Fatalf("dependency failure mutated runtime: %#v", runtime.events)
	}
}

func TestApplyDownUsesReverseDependencyAndNetworkNameOrder(t *testing.T) {
	store := state.New(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "first-id", Name: "first", Stack: "demo", State: domain.MachineRunning},
		{ID: "second-id", Name: "second", Stack: "demo", State: domain.MachineRunning},
	} {
		if err := store.Add(machine); err != nil {
			t.Fatal(err)
		}
	}
	for _, network := range []domain.Network{
		{ID: "a-id", Name: "a", Stack: "demo", MTU: 1500},
		{ID: "z-id", Name: "z", Stack: "demo", MTU: 1500},
	} {
		if err := store.AddNetwork(network); err != nil {
			t.Fatal(err)
		}
	}
	runtime := &recordingRuntime{}
	service := NewStackService(store, runtime)
	config := Config{Name: "demo", VMs: map[string]VMConfig{
		"first": {}, "second": {DependsOn: []string{"first"}},
	}}
	plan, err := service.PlanDown(config, DownOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.ApplyDown(context.Background(), plan); err != nil {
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
