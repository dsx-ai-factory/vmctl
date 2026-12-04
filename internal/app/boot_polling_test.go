// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/acceleration"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/lifecycle"
	"github.com/NVIDIA/vmctl/internal/reconcile"
	"github.com/NVIDIA/vmctl/internal/state"
	"github.com/NVIDIA/vmctl/internal/vmd"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
)

// Exercise the power broker and scheduler with controlled restart execution.
func TestPollingAllowsAcceptedRestartToComplete(t *testing.T) {
	config := vmdconfig.Default()
	directory := t.TempDir()
	store := state.MustNew(directory)
	bmc := domain.Machine{ID: "bmc-id", Name: "bmc", VsockCID: 88, State: domain.MachineRunning}
	host := domain.Machine{
		ID: "host-id", Name: "host", State: domain.MachineRunning,
		Runtime: &domain.Runtime{
			Generation: "host-generation", Phase: domain.RuntimeRunning,
			PIDFile: "/runtime/host/qemu.pid", QMPPath: "/runtime/host/qmp.sock",
			PID: 4141, ProcessStartTime: 72, HostBootID: "host-boot", Accelerator: acceleration.TCG,
		},
	}
	for _, machine := range []domain.Machine{bmc, host} {
		if err := store.Add(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.ConfigurePowerBinding(t.Context(), bmc.ID, host.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})

	type attempt struct {
		ctx      context.Context
		complete chan struct{}
	}
	attempts := make(chan attempt)
	restarted := make(chan struct{})
	priority := reconcile.NewBackgroundPriority(0)
	background := reconcile.NewBackgroundService(func(string, vmdconfig.VMDConfig) (reconcile.StartupRuntime, error) {
		return reconcile.StartupRuntime{ReconcileMachine: func(ctx context.Context, machineID string) error {
			if machineID != host.ID {
				return nil
			}
			select {
			case <-restarted:
				return nil
			default:
			}
			current := attempt{ctx: ctx, complete: make(chan struct{})}
			select {
			case attempts <- current:
			case <-ctx.Done():
				return ctx.Err()
			}
			select {
			case <-current.complete:
				close(restarted)
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}}, nil
	}, priority)
	backgroundCtx, stopBackground := context.WithCancel(t.Context())
	backgroundDone := make(chan error, 1)
	go func() { backgroundDone <- background.Run(backgroundCtx) }()
	t.Cleanup(func() {
		stopBackground()
		if err := <-backgroundDone; err != nil {
			t.Errorf("background service: %v", err)
		}
	})

	executor := powerExecutor{priority: priority, factory: func(_ context.Context, scope Scope) (Runtime, error) {
		current, err := state.New(scope.StateDir, scope.VMDConfig)
		if err != nil {
			return Runtime{}, err
		}
		return Runtime{machinePower: lifecycle.NewMachineService(current, nil, nil, nil, scope.VMDConfig), Close: current.Close}, nil
	}}
	broker := vmd.PowerBroker{
		Registry: powerTestRegistry{directory: directory}, Executor: executor,
		RequestReconcile: background.RequestMachine,
	}
	t.Cleanup(broker.StopWorkers)
	if powerState, err := broker.Apply(t.Context(), bmc.VsockCID, "ForceRestart"); err != nil || powerState != "on" {
		t.Fatalf("Apply(ForceRestart) = %q, %v", powerState, err)
	}

	machines := NewMachineService(MachineServiceConfig{ListResolved: store.List, ResolveMachine: store.Resolve})
	unexpectedRefresh := func(string, vmdconfig.VMDConfig) { t.Fatal("observation scheduled runtime watch work") }
	observe := daemonCommandWithRuntimeWatches(func(ctx context.Context, invocation vmd.CommandInvocation) (int, error) {
		args := invocation.Arguments
		if args[len(args)-1] == host.ID {
			_, err := machines.Inspect(ctx, MachineTargetRequest{Target: host.ID})
			return 0, err
		}
		_, err := machines.List(ctx, ListMachinesRequest{})
		return 0, err
	}, unexpectedRefresh, unexpectedRefresh)
	var current attempt
	select {
	case current = <-attempts:
	case <-time.After(10 * time.Second):
		t.Fatal("accepted restart was never attempted")
	}
	queries := [][]string{{"ps"}, {"inspect", host.ID}, {"machine", "inspect", host.ID}}
	for i := range 30 {
		args := append([]string{"--state-dir", directory}, queries[i%len(queries)]...)
		code, err := observe(t.Context(), vmd.CommandInvocation{
			StateDir: directory, Arguments: args, Configuration: config,
		})
		if err != nil || code != 0 {
			t.Fatalf("%v failed: exit %d, %v", args, code, err)
		}
		if current.ctx.Err() != nil {
			t.Fatal("polling interrupted accepted restart")
		}
	}
	close(current.complete)
	select {
	case <-restarted:
	case <-time.After(10 * time.Second):
		t.Fatal("accepted restart did not complete")
	}

	saved, err := store.Resolve(t.Context(), host.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.BootIntent == nil {
		t.Fatal("force restart was acknowledged without a saved boot intent")
	}
}
