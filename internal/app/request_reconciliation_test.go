// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/backend"
	"github.com/NVIDIA/vmctl/internal/domain"
	vmstack "github.com/NVIDIA/vmctl/internal/stack"
	"github.com/NVIDIA/vmctl/internal/state"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
)

type requestRecoveryTrap struct {
	backend.VM
	observations int
}

func (b *requestRecoveryTrap) Alive(context.Context, domain.Machine) (bool, error) {
	b.observations++
	return false, errors.New("unrelated runtime recovery is unavailable")
}

func TestRequestsIsolateUnrelatedReconciliationFailures(t *testing.T) {
	for _, daemonRequest := range []bool{false, true} {
		t.Run(map[bool]string{false: "local", true: "daemon"}[daemonRequest], func(t *testing.T) {
			directory := t.TempDir()
			store := state.MustNew(directory)
			machine := domain.Machine{ID: "broken-runtime", Name: "node", Stack: "lab", State: domain.MachineRunning, Runtime: &domain.Runtime{PIDFile: "/unavailable/qemu.pid"}}
			if err := store.Add(t.Context(), machine); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			runtimeBackend := &requestRecoveryTrap{}
			runtime, err := NewRuntimeFactory(RuntimeDependencies{Backend: runtimeBackend})(t.Context(), Scope{StateDir: directory, DaemonRequest: daemonRequest})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := runtime.Close(); err != nil {
					t.Error(err)
				}
			})
			for name, request := range map[string]func() error{
				"list machines": func() error { _, err := runtime.Machines.List(t.Context(), ListMachinesRequest{}); return err },
				"start machine": func() error {
					_, err := runtime.Machines.Start(t.Context(), StartMachineRequest{Target: machine.Name})
					return err
				},
				"inspect machine": func() error {
					_, err := runtime.Machines.Inspect(t.Context(), MachineTargetRequest{Target: machine.ID})
					return err
				},
				"inspect exact machine": func() error {
					_, err := runtime.Machines.InspectExact(t.Context(), MachineTargetRequest{Target: machine.ID})
					return err
				},
				"list images":   func() error { _, err := runtime.Images.List(t.Context(), ListImagesRequest{}); return err },
				"list networks": func() error { _, err := runtime.Networks.List(t.Context(), ListNetworksRequest{}); return err },
				"list stack": func() error {
					_, err := runtime.Stacks.List(t.Context(), StackListRequest{Config: vmstack.Config{Name: "lab"}})
					return err
				},
			} {
				t.Run(name, func(t *testing.T) {
					runtimeBackend.observations = 0
					err := request()
					targeted := name == "start machine" || name == "inspect machine" || name == "inspect exact machine" || name == "list stack"
					if (err != nil) != targeted {
						t.Fatalf("targeted=%t error=%v", targeted, err)
					}
					if runtimeBackend.observations != 1 {
						t.Fatalf("request performed %d maintenance observations", runtimeBackend.observations)
					}
				})
			}
		})
	}
}

func TestCanceledRequestDoesNotOpenRuntime(t *testing.T) {
	opened := false
	factory := NewRuntimeFactory(RuntimeDependencies{OpenStore: func(string, vmdconfig.VMDConfig) (*state.Store, func() error, error) {
		opened = true
		return nil, nil, errors.New("unexpected state access")
	}})
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := factory(ctx, Scope{StateDir: "/unopened"}); !errors.Is(err, context.Canceled) || opened {
		t.Fatalf("canceled runtime construction: opened=%t error=%v", opened, err)
	}
}

func TestRequestRecoveryOrdersFailuresBeforeTargetAndOperation(t *testing.T) {
	for _, targetFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "target succeeds", true: "target fails"}[targetFails], func(t *testing.T) {
			failure := errors.New("recovery failed")
			var calls []string
			item := func(name string, selected bool, err error) recoveryItem {
				return recoveryItem{selected, func(context.Context) error { calls = append(calls, name); return err }}
			}
			var targetErr error
			if targetFails {
				targetErr = failure
			}
			// Put the target first in inventory to prove it is deferred until all unrelated work.
			items := []recoveryItem{item("target", true, targetErr), item("broken unrelated", false, failure), item("healthy unrelated", false, nil)}
			err := runRequestRecovery(t.Context(), items, time.Second)
			if err == nil {
				calls = append(calls, "operation")
			}
			want := []string{"broken unrelated", "healthy unrelated", "target"}
			if !targetFails {
				want = append(want, "operation")
			}
			if !reflect.DeepEqual(calls, want) || (targetFails && !errors.Is(err, failure)) || (!targetFails && err != nil) {
				t.Fatalf("calls=%v error=%v; want %v", calls, err, want)
			}
		})
	}
}

func TestRequestRecoveryMovesOnAfterUnrelatedTimeout(t *testing.T) {
	attempted := false
	err := runRequestRecovery(t.Context(), []recoveryItem{
		{false, func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() }},
		{true, func(context.Context) error { attempted = true; return nil }},
	}, time.Millisecond)
	if err != nil || !attempted {
		t.Fatalf("target attempted=%t error=%v", attempted, err)
	}
}

func TestRequestRecoveryCancellationStopsPass(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	attempted := false
	err := runRequestRecovery(ctx, []recoveryItem{
		{false, func(context.Context) error { cancel(); return context.Canceled }},
		{true, func(context.Context) error { attempted = true; return nil }},
	}, time.Second)
	if !errors.Is(err, context.Canceled) || attempted {
		t.Fatalf("target attempted=%t error=%v", attempted, err)
	}
}

// A failed kill lets the test inspect the durable force upgrade without touching
// a real hypervisor or deleting the pending teardown.
type teardownRecoveryBackend struct {
	backend.VM
	failure error
	kills   int
}

func (b *teardownRecoveryBackend) Kill(context.Context, domain.Machine) error {
	b.kills++
	return b.failure
}
func (b *teardownRecoveryBackend) Alive(context.Context, domain.Machine) (bool, error) {
	return true, nil
}

func TestStackDownForceReachesPendingTeardown(t *testing.T) {
	for _, registered := range []bool{false, true} {
		t.Run(map[bool]string{false: "manifest", true: "registered"}[registered], func(t *testing.T) {
			directory := t.TempDir()
			store := state.MustNew(directory)
			machine := domain.Machine{ID: "node-id", Name: "node", Stack: "lab", State: domain.MachineStopped, Runtime: &domain.Runtime{Generation: "old-runtime"}}
			if err := store.Add(t.Context(), machine); err != nil {
				t.Fatal(err)
			}
			if err := store.UpsertStackRegistration(t.Context(), domain.StackRegistration{Name: "lab"}); err != nil {
				t.Fatal(err)
			}
			if err := store.BeginStackTeardown(t.Context(), domain.StackTeardown{Stack: "lab", Machines: []string{machine.ID}}); err != nil {
				t.Fatal(err)
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			failure := errors.New("kill failed")
			b := &teardownRecoveryBackend{failure: failure}
			runtime, err := NewRuntimeFactory(RuntimeDependencies{Backend: b})(t.Context(), Scope{StateDir: directory})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := runtime.Close(); err != nil {
					t.Error(err)
				}
			}()
			if registered {
				_, err = runtime.Stacks.DownRegistered(t.Context(), StackTargetRequest{Name: "lab", Force: true})
			} else {
				_, err = runtime.Stacks.Down(t.Context(), vmstack.Config{Name: "lab"}, vmstack.DownOptions{Force: true})
			}
			if !errors.Is(err, failure) || b.kills != 1 {
				t.Fatalf("kill calls=%d error=%v", b.kills, err)
			}
			check := state.MustNew(directory)
			defer func() {
				if err := check.Close(); err != nil {
					t.Error(err)
				}
			}()
			plan, err := check.StackTeardown(t.Context(), "lab")
			if err != nil || !plan.Force {
				t.Fatalf("pending plan=%+v error=%v", plan, err)
			}
		})
	}
}

func TestStackStopReconcilesOnlySelectedMachinesFatally(t *testing.T) {
	for _, selectedFails := range []bool{false, true} {
		t.Run(map[bool]string{false: "broken sibling", true: "broken selected machine"}[selectedFails], func(t *testing.T) {
			directory := t.TempDir()
			store := state.MustNew(directory)
			for _, name := range []string{"selected", "sibling"} {
				if err := store.Add(t.Context(), domain.Machine{ID: name + "-id", Name: name, Stack: "lab", State: domain.MachineStopped}); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.Close(); err != nil {
				t.Fatal(err)
			}
			failure := errors.New("recovery unavailable")
			var calls []string
			runtime, err := NewRuntimeFactory(RuntimeDependencies{MachineRecovery: func(*state.Store) func(context.Context, string) error {
				return func(_ context.Context, id string) error {
					calls = append(calls, id)
					if id == "sibling-id" || selectedFails {
						return failure
					}
					return nil
				}
			}})(t.Context(), Scope{StateDir: directory})
			if err != nil {
				t.Fatal(err)
			}
			defer func() {
				if err := runtime.Close(); err != nil {
					t.Error(err)
				}
			}()
			_, err = runtime.Stacks.Stop(t.Context(), vmstack.Config{Name: "lab", VMs: map[string]vmstack.VMConfig{"selected": {}, "sibling": {}}}, []string{"selected"})
			if (err != nil) != selectedFails {
				t.Fatalf("selected fails=%t error=%v", selectedFails, err)
			}
			if selectedFails && !errors.Is(err, failure) {
				t.Fatalf("lost recovery cause: %v", err)
			}
			if !reflect.DeepEqual(calls, []string{"sibling-id", "selected-id"}) {
				t.Fatalf("recovery order=%v", calls)
			}
		})
	}
}
