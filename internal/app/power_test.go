// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	qemubackend "github.com/nvidia-dev/vmctl/internal/backend/qemu"
	qemudry "github.com/nvidia-dev/vmctl/internal/clients/qemu/dryrun"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/invocation"
	"github.com/nvidia-dev/vmctl/internal/reconcile"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

func TestPowerExecutorUsesTypedMachineOperations(t *testing.T) {
	config := vmdconfig.Default()
	config.DatabaseLockTimeout = 47 * time.Second
	directory := t.TempDir()
	machine := domain.Machine{
		ID: "target-id", Name: "target", State: domain.MachineRunning,
		// Restart is deliberately absent from CLI JSON. Typed inspection must
		// preserve it along with the public snapshot fields.
		Restart: &domain.MachineRestart{Force: true},
	}
	var calls []string
	closed := 0
	change := func(operation string) ChangeMachineState {
		return func(_ context.Context, request MachineTargetRequest) (MachineResponse, error) {
			if request.Target != machine.ID {
				t.Fatalf("%s target = %q", operation, request.Target)
			}
			calls = append(calls, operation)
			return MachineResponse{Machine: machine}, nil
		}
	}
	executor := powerExecutor{factory: func(_ context.Context, scope Scope) (Runtime, error) {
		if scope.StateDir != directory || scope.WorkingDir != directory || scope.VMDConfig != config || !scope.DaemonRequest || scope.ProcessOnly {
			t.Fatal("power operation received the wrong application scope")
		}
		return Runtime{
			StateDir: directory,
			Machines: MachineService{
				Inspect: InspectMachine(change("inspect")), Stop: change("stop"), Kill: change("kill"),
				Start: func(_ context.Context, request StartMachineRequest) (MachineResponse, error) {
					if request != (StartMachineRequest{Target: machine.ID}) {
						t.Fatalf("start request = %#v", request)
					}
					calls = append(calls, "start")
					return MachineResponse{Machine: machine}, nil
				},
			},
			Close: func() error { closed++; return nil },
		}, nil
	}}
	observed, err := executor.Inspect(t.Context(), directory, machine.ID, config)
	if err != nil || !reflect.DeepEqual(observed, machine) {
		t.Fatalf("Inspect = %#v, %v; want the complete typed machine", observed, err)
	}
	for _, action := range []string{"On", "ForceOn", "GracefulShutdown", "ForceOff"} {
		if err := executor.Apply(t.Context(), directory, machine.ID, action, config); err != nil {
			t.Fatalf("Apply(%s): %v", action, err)
		}
	}
	if !reflect.DeepEqual(calls, []string{"inspect", "start", "start", "stop", "kill"}) || closed != 5 {
		t.Fatalf("calls = %#v, closed runtimes = %d", calls, closed)
	}
}

func TestPowerExecutorPreservesApplicationError(t *testing.T) {
	cause := errors.New("application runtime could not be opened")
	executor := powerExecutor{factory: func(context.Context, Scope) (Runtime, error) { return Runtime{}, cause }}
	_, err := executor.Inspect(t.Context(), t.TempDir(), "target-id", vmdconfig.Default())
	if !errors.Is(err, cause) {
		t.Fatalf("Inspect error = %v, want original application error", err)
	}
	if err.Error() != "BMC power operation could not be completed" {
		t.Fatalf("Inspect diagnostic = %q", err)
	}
}

func TestPowerExecutorPreservesOperationAndCleanupFailures(t *testing.T) {
	for _, failOperation := range []bool{false, true} {
		t.Run(map[bool]string{false: "cleanup", true: "operation and cleanup"}[failOperation], func(t *testing.T) {
			cause := &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "target is busy"}
			cleanup := errors.New("runtime release failed")
			var stderr bytes.Buffer
			closed := 0
			executor := powerExecutor{stderr: &stderr, factory: func(context.Context, Scope) (Runtime, error) {
				return Runtime{
					Machines: MachineService{Kill: func(context.Context, MachineTargetRequest) (MachineResponse, error) {
						if failOperation {
							return MachineResponse{}, cause
						}
						return MachineResponse{}, nil
					}},
					Close: func() error { closed++; return cleanup },
				}, nil
			}}
			err := executor.Apply(t.Context(), "/state", "target-id", "ForceOff", vmdconfig.Default())
			if !errors.Is(err, cleanup) || closed != 1 {
				t.Fatalf("Apply error = %v, closed runtimes = %d", err, closed)
			}
			if failOperation && (!errors.Is(err, cause) || !diagnostic.IsCode(err, diagnostic.CodeConflict)) {
				t.Fatalf("original classified failure was lost: %v", err)
			}
			if err.Error() != "BMC power operation could not be completed" || stderr.Len() != 0 {
				t.Fatalf("terminal error was exposed or rendered inside the service: %q; stderr bytes = %d", err, stderr.Len())
			}
		})
	}
}

func TestPowerExecutorPreservesForegroundPriorityAndRequestContext(t *testing.T) {
	t.Setenv("VM_POWER_TEST_VALUE", "scoped-value")
	directory := t.TempDir()
	config := vmdconfig.Default()
	priority := reconcile.NewBackgroundPriority(0)
	backgroundCtx, done, _, ok := priority.BeginBackground(t.Context(), directory)
	if !ok {
		t.Fatal("background work was unexpectedly blocked")
	}
	defer done()
	closed, monitored := false, false
	cause := errors.New("operation failed")
	executor := powerExecutor{
		priority: priority,
		factory: func(ctx context.Context, scope Scope) (Runtime, error) {
			if backgroundCtx.Err() == nil {
				t.Fatal("BMC operation did not preempt background work")
			}
			if got, ok := invocation.Directory(ctx); !ok || got != directory {
				t.Fatalf("request directory = %q, present = %t", got, ok)
			}
			if got, ok := invocation.LookupEnv(ctx, "VM_POWER_TEST_VALUE"); !ok || got != "scoped-value" {
				t.Fatal("request environment was not passed to the application")
			}
			if deadline, ok := ctx.Deadline(); !ok || time.Until(deadline) > config.ActionTimeout {
				t.Fatal("BMC operation did not retain the action timeout")
			}
			return Runtime{
				Machines: MachineService{Inspect: func(context.Context, MachineTargetRequest) (MachineResponse, error) {
					return MachineResponse{}, cause
				}},
				Close: func() error { closed = true; return nil },
			}, nil
		},
		requestMonitor: func(got string, gotConfig vmdconfig.VMDConfig) {
			if !closed || got != directory || gotConfig != config {
				t.Fatal("runtime watches were refreshed before cleanup or with the wrong scope")
			}
			monitored = true
		},
	}
	_, err := executor.Inspect(t.Context(), directory, "target-id", config)
	if !errors.Is(err, cause) || !monitored {
		t.Fatalf("Inspect error = %v, monitor refreshed = %t", err, monitored)
	}
}

func TestPowerExecutorTimeoutClosesRuntime(t *testing.T) {
	config := vmdconfig.Default()
	closed := false
	executor := powerExecutor{factory: func(context.Context, Scope) (Runtime, error) {
		return Runtime{
			Machines: MachineService{Stop: func(ctx context.Context, _ MachineTargetRequest) (MachineResponse, error) {
				<-ctx.Done()
				return MachineResponse{}, ctx.Err()
			}},
			Close: func() error { closed = true; return nil },
		}, nil
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	err := executor.Apply(ctx, "/state", "target-id", "GracefulShutdown", config)
	if !errors.Is(err, context.DeadlineExceeded) || !closed {
		t.Fatalf("Apply error = %v, runtime closed = %t", err, closed)
	}
}

func TestPowerExecutorRejectsUnsupportedAndUnavailableOperations(t *testing.T) {
	for _, action := range []string{"ForceRestart", "PowerCycle", "unknown"} {
		err := (powerExecutor{}).Apply(t.Context(), "/state", "target-id", action, vmdconfig.Default())
		if err == nil || err.Error() != "BMC power action is not supported" {
			t.Fatalf("Apply(%s) error = %v", action, err)
		}
	}
	_, err := (powerExecutor{}).Inspect(t.Context(), "/state", "target-id", vmdconfig.Default())
	if err == nil || err.Error() != "BMC power application runtime is unavailable" {
		t.Fatalf("Inspect error = %v", err)
	}
	for _, operation := range []string{"inspect", "On", "GracefulShutdown", "ForceOff"} {
		closed := false
		executor := powerExecutor{factory: func(context.Context, Scope) (Runtime, error) {
			return Runtime{Close: func() error { closed = true; return nil }}, nil
		}}
		if operation == "inspect" {
			_, err = executor.Inspect(t.Context(), "/state", "target-id", vmdconfig.Default())
		} else {
			err = executor.Apply(t.Context(), "/state", "target-id", operation, vmdconfig.Default())
		}
		if err == nil || !diagnostic.IsCode(err, diagnostic.CodeUnavailable) || !closed {
			t.Fatalf("%s error = %v, runtime closed = %t", operation, err, closed)
		}
	}
}

func TestPowerExecutorDrivesLifecycleThroughSharedApplicationRuntime(t *testing.T) {
	config := vmdconfig.Default()
	directory := t.TempDir()
	stores := state.NewSharedStores()
	store, release, err := stores.Open(directory, config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := release(); err != nil {
			t.Error(err)
		}
		if err := stores.Close(); err != nil {
			t.Error(err)
		}
	})
	machine := domain.Machine{
		ID: "machine-id", Name: "node", DiskPath: "/images/node.qcow2",
		Arch: "x86_64", CPUs: 2, MemoryMiB: 1024, State: domain.MachineStopped,
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	runtime := qemudry.New(t.TempDir())
	executor := powerExecutor{factory: NewRuntimeFactory(RuntimeDependencies{
		OpenStore: stores.Open, Backend: qemubackend.NewWithClient(runtime),
	})}
	for _, step := range []struct {
		action string
		state  domain.MachineState
	}{
		{action: "On", state: domain.MachineRunning},
		{action: "GracefulShutdown", state: domain.MachineStopped},
		{action: "ForceOn", state: domain.MachineRunning},
		{action: "ForceOff", state: domain.MachineStopped},
	} {
		if err := executor.Apply(t.Context(), directory, machine.ID, step.action, config); err != nil {
			t.Fatalf("Apply(%s): %v", step.action, err)
		}
		saved, err := store.Resolve(t.Context(), machine.ID)
		if err != nil || saved.State != step.state {
			t.Fatalf("%s saved state = %s, %v; want %s", step.action, saved.State, err, step.state)
		}
		observed, err := executor.Inspect(t.Context(), directory, machine.ID, config)
		if err != nil || !reflect.DeepEqual(observed, saved) {
			t.Fatalf("%s inspection differs from saved state: %v", step.action, err)
		}
	}
}
