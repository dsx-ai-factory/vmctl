// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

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

type recordingRuntime struct {
	events        []string
	createStopped bool
}

func (r *recordingRuntime) CreateNetwork(_ context.Context, network domain.Network) error {
	r.events = append(r.events, "create-network:"+network.Name)
	return nil
}
func (r *recordingRuntime) CreateMachine(_ context.Context, machine ResolvedMachine) (domain.Machine, error) {
	r.events = append(r.events, "create-machine:"+machine.Spec.Name)
	if r.createStopped {
		return domain.Machine{ID: machine.Spec.ID, Name: machine.Spec.Name, State: domain.MachineStopped}, nil
	}
	return domain.Machine{ID: machine.Spec.ID, Name: machine.Spec.Name, State: domain.MachineRunning}, nil
}
func (r *recordingRuntime) ConfigurePowerBinding(_ context.Context, bmcMachineID, targetMachineID string) error {
	if targetMachineID != "" {
		r.events = append(r.events, "power-binding:"+bmcMachineID+":"+targetMachineID)
	}
	return nil
}
func (r *recordingRuntime) AttachMachineNetwork(_ context.Context, target, _ string, nic domain.MachineNIC) (domain.Machine, error) {
	r.events = append(r.events, "attach-network:"+target+":"+nic.NetworkName)
	return domain.Machine{ID: target, State: domain.MachineRunning}, nil
}
func (r *recordingRuntime) UpdateMachineNetworks(_ context.Context, target, _ string, _, desired []domain.MachineNIC) (domain.Machine, error) {
	names := make([]string, 0, len(desired))
	for _, nic := range desired {
		names = append(names, nic.NetworkName)
	}
	r.events = append(r.events, "update-networks:"+target+":"+strings.Join(names, ","))
	return domain.Machine{ID: target, State: domain.MachineStopped, NICs: append([]domain.MachineNIC(nil), desired...)}, nil
}
func (r *recordingRuntime) StartMachine(_ context.Context, target string, _ bool) (domain.Machine, error) {
	r.events = append(r.events, "start:"+target)
	return domain.Machine{ID: target, State: domain.MachineRunning}, nil
}
func (r *recordingRuntime) WaitMachineReady(_ context.Context, target, _ string) error {
	r.events = append(r.events, "wait:"+target)
	return nil
}
func (r *recordingRuntime) StopMachine(_ context.Context, target string) (domain.Machine, error) {
	r.events = append(r.events, "stop:"+target)
	return domain.Machine{ID: target, State: domain.MachineStopped}, nil
}
func (r *recordingRuntime) KillMachine(_ context.Context, target string) (domain.Machine, error) {
	r.events = append(r.events, "kill:"+target)
	return domain.Machine{ID: target, State: domain.MachineStopped}, nil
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

func TestStackUpConfiguresPowerBindingBeforeStartingBMC(t *testing.T) {
	store := state.MustNew(t.TempDir())
	runtime := &recordingRuntime{createStopped: true}
	service := deterministicStackService(store, runtime, "bmc-id", "host-id")
	config := Config{Name: "demo", VMs: map[string]VMConfig{
		"host": {Image: "base"},
		"bmc":  {Image: "base", PowerTarget: "host"},
	}}
	targets, err := service.ResolveUp(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	request := UpRequest{Config: config, Machines: map[string]ResolvedMachine{
		"host": resolvedStackMachine("host-id", "host", "demo", ""),
		"bmc":  resolvedStackMachine("bmc-id", "bmc", "demo", ""),
	}}
	if _, err := service.Up(t.Context(), config, targets, request); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"create-machine:host", "start:host-id",
		"create-machine:bmc", "power-binding:bmc-id:host-id", "start:bmc-id",
		"inspect-exports:demo",
	}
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

func TestStackUpHotAttachesAppendedNetworkWithoutRestart(t *testing.T) {
	store := state.MustNew(t.TempDir())
	admin := domain.MachineNIC{AttachmentID: "admin-id", Slot: 0, NetworkID: "admin-id", NetworkName: "admin", MAC: "02:00:00:00:00:01"}
	data := domain.MachineNIC{AttachmentID: "data-id", NetworkID: "data-id", NetworkName: "data", MAC: "02:00:00:00:00:02"}
	machine := matchingStackMachine(domain.MachineRunning, []domain.MachineNIC{admin})
	machine.Runtime = &domain.Runtime{QMPPath: "/qmp", BootID: "boot", NetworkTopologyVersion: 1, MaxNICSlots: 8, NICs: []domain.RuntimeNIC{{AttachmentID: admin.AttachmentID, Slot: admin.Slot, NetworkID: admin.NetworkID, Phase: domain.RuntimeNICAttached}}}
	for _, network := range []domain.Network{{ID: "admin-id", Name: "admin", Bridge: "vmbadmin"}, {ID: "data-id", Name: "data", Bridge: "vmbdata"}} {
		if err := store.AddNetwork(t.Context(), network); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	runtime := &recordingRuntime{}
	service := NewStackService(store, runtime)
	config := Config{Name: "demo", VMs: map[string]VMConfig{"node": {NICs: []NICConfig{{Network: "admin"}, {Network: "data"}}}}}
	targets, err := service.ResolveUp(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	resolved := matchingResolvedStackMachine(machine, []domain.MachineNIC{admin, data})
	result, err := service.Up(t.Context(), config, targets, UpRequest{Config: config, Machines: map[string]ResolvedMachine{"node": resolved}})
	if err != nil {
		t.Fatal(err)
	}
	wantEvents := []string{"attach-network:machine-id:data", "inspect-exports:demo"}
	if !reflect.DeepEqual(runtime.events, wantEvents) || !reflect.DeepEqual(result.ResourceIDs, []string{"machine-id"}) {
		t.Fatalf("events/result = %#v/%#v, want %#v/machine ID", runtime.events, result.ResourceIDs, wantEvents)
	}
}

func TestStackUpRemovalRequiresAuthorizationThenRecyclesOnce(t *testing.T) {
	for _, test := range []struct {
		name  string
		force bool
		first string
	}{{name: "graceful", first: "stop:machine-id"}, {name: "forced", force: true, first: "kill:machine-id"}} {
		t.Run(test.name, func(t *testing.T) {
			store := state.MustNew(t.TempDir())
			admin := domain.MachineNIC{AttachmentID: "admin-id", Slot: 0, NetworkID: "admin-id", NetworkName: "admin", MAC: "02:00:00:00:00:01"}
			data := domain.MachineNIC{AttachmentID: "data-id", Slot: 1, NetworkID: "data-id", NetworkName: "data", MAC: "02:00:00:00:00:02"}
			machine := matchingStackMachine(domain.MachineRunning, []domain.MachineNIC{admin, data})
			machine.Runtime = &domain.Runtime{QMPPath: "/qmp", BootID: "boot", NetworkTopologyVersion: 1, MaxNICSlots: 8}
			for _, network := range []domain.Network{{ID: "admin-id", Name: "admin", Bridge: "vmbadmin"}, {ID: "data-id", Name: "data", Bridge: "vmbdata"}} {
				if err := store.AddNetwork(t.Context(), network); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.Add(t.Context(), machine); err != nil {
				t.Fatal(err)
			}
			runtime := &recordingRuntime{}
			service := NewStackService(store, runtime)
			config := Config{Name: "demo", VMs: map[string]VMConfig{"node": {NICs: []NICConfig{{Network: "admin"}}}}}
			targets, err := service.ResolveUp(t.Context(), config)
			if err != nil {
				t.Fatal(err)
			}
			resolved := matchingResolvedStackMachine(machine, []domain.MachineNIC{admin})
			request := UpRequest{Config: config, Machines: map[string]ResolvedMachine{"node": resolved}}
			if test.force {
				request.RestartAuthorized, request.ForceRestart = true, true
			} else {
				_, err = service.Up(t.Context(), config, targets, request)
				var restart *GuestRestartRequiredError
				if !errors.As(err, &restart) || !reflect.DeepEqual(restart.Machines, []string{"node"}) {
					t.Fatalf("authorization error = %#v, want node restart", err)
				}
				if len(runtime.events) != 0 {
					t.Fatalf("authorization failure caused effects: %#v", runtime.events)
				}
				request.RestartAuthorized = true
			}
			if _, err := service.Up(t.Context(), config, targets, request); err != nil {
				t.Fatal(err)
			}
			want := []string{test.first, "update-networks:machine-id:admin", "start:machine-id", "inspect-exports:demo"}
			if !reflect.DeepEqual(runtime.events, want) {
				t.Fatalf("events = %#v, want one recycle %#v", runtime.events, want)
			}
		})
	}
}

func TestStackUpNICPlannerKeepsMembershipRulesNarrow(t *testing.T) {
	admin := domain.MachineNIC{AttachmentID: "admin-id", Slot: 0, NetworkID: "admin-id", NetworkName: "admin", MAC: "02:00:00:00:00:01"}
	data := domain.MachineNIC{AttachmentID: "data-id", Slot: 2, NetworkID: "data-id", NetworkName: "data", MAC: "02:00:00:00:00:02"}
	machine := matchingStackMachine(domain.MachineRunning, []domain.MachineNIC{admin, data})
	machine.Runtime = &domain.Runtime{NetworkTopologyVersion: 1, MaxNICSlots: 8}

	appendNIC := domain.MachineNIC{NetworkID: "storage-id", NetworkName: "storage", MAC: "02:00:00:00:00:03"}
	plan, _, different, err := planStackMachineNICs(matchingResolvedStackMachine(machine, []domain.MachineNIC{admin, data, appendNIC}).Spec, machine)
	if err != nil || different || !plan.membershipChanged || plan.recycle || len(plan.additions) != 1 || plan.additions[0].Slot != 1 {
		t.Fatalf("append plan = %#v, different=%v, err=%v", plan, different, err)
	}

	for _, test := range []struct {
		name    string
		desired []domain.MachineNIC
		want    string
	}{
		{name: "insert", desired: []domain.MachineNIC{admin, appendNIC, data}, want: "must be appended"},
		{name: "reorder", desired: []domain.MachineNIC{data, admin}, want: "reordered"},
		{name: "change MAC", desired: []domain.MachineNIC{admin, {NetworkID: data.NetworkID, NetworkName: data.NetworkName, MAC: "02:00:00:00:00:ff"}}, want: "MAC, or IP"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, _, _, err := planStackMachineNICs(matchingResolvedStackMachine(machine, test.desired).Spec, machine)
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("plan error = %v, want %q", err, test.want)
			}
		})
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
	delete(request.Machines, "node")
	if _, err := service.Up(t.Context(), config, targets, request); err == nil {
		t.Fatal("Up unexpectedly succeeded")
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
	if err := store.Add(t.Context(), domain.Machine{ID: "concurrent-id", Name: "node", Stack: "other", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}

	if _, err := service.Up(t.Context(), config, targets, request); !errors.Is(err, ErrStackChanged) {
		t.Fatalf("Up error = %v, want ErrStackChanged", err)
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
	if err := store.AddNetwork(t.Context(), domain.Network{ID: "concurrent-id", Name: "b", Stack: "other", MTU: 1500}); err != nil {
		t.Fatal(err)
	}

	if _, err := service.Up(t.Context(), config, targets, request); !errors.Is(err, ErrStackChanged) {
		t.Fatalf("Up error = %v, want ErrStackChanged", err)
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

func TestStackStopSkipsMachinesAlreadyStopped(t *testing.T) {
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
	result, err := service.Stop(t.Context(), config, nil)
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"stop:first-id"}; !reflect.DeepEqual(runtime.events, want) {
		t.Fatalf("events = %#v, want %#v", runtime.events, want)
	}
	if want := []string{"first-id"}; !reflect.DeepEqual(result.ResourceIDs, want) {
		t.Fatalf("resource IDs = %#v, want %#v", result.ResourceIDs, want)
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

func matchingStackMachine(state domain.MachineState, nics []domain.MachineNIC) domain.Machine {
	return domain.Machine{
		ID: "machine-id", Name: "node", Stack: "demo", State: state,
		Arch: "x86_64", MaxNICSlots: 8, NICs: append([]domain.MachineNIC(nil), nics...),
	}
}

func matchingResolvedStackMachine(machine domain.Machine, nics []domain.MachineNIC) ResolvedMachine {
	return ResolvedMachine{
		Spec: machinespec.ResolvedMachineSpec{
			ID: machine.ID, Name: machine.Name, Stack: machine.Stack,
			Image: machinespec.ImageIdentity{ID: machine.BackingImageID, Tag: machine.Image, Hash: machine.BackingImageHash},
			Arch:  machine.Arch, MachineType: machine.MachineType, CPUModel: machine.CPUModel,
			SMBIOSManufacturer: machine.SMBIOSManufacturer, SMBIOSProduct: machine.SMBIOSProduct, SMBIOSSerial: machine.SMBIOSSerial,
			CPUs: machine.CPUs, MemoryMiB: machine.MemoryMiB, MaxNICSlots: machine.MaxNICSlots,
			NICModel: machine.NICModel, Firmware: machine.Firmware,
			NICs: append([]domain.MachineNIC(nil), nics...), AllowEgress: machine.AllowEgress,
			Publications: append([]domain.PortPublication(nil), machine.Publications...), Environment: machine.Env,
			BootOnceNetwork: machine.BootOnceNetwork, VsockCID: machine.VsockCID, SSHUser: machine.SSHUser,
			ImageProbes: machine.ImageProbes, ProbeOverride: machine.ProbeOverride, Probes: machine.Probes,
		},
		Image: domain.Image{ID: machine.BackingImageID, Tag: machine.Image, Hash: machine.BackingImageHash},
	}
}
