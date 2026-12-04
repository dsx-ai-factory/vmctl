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

// This characterizes a field pattern: a BMC issues ForceRestart for its bound
// host while another client lists machines in the same state directory every
// two seconds. The restart is accepted through the real power broker and its
// reconciliation is scheduled through the real background service and
// priority gate. Only the restart execution is modeled.
//
// The model is one step that needs three seconds without interruption and
// starts over when canceled. An attempt that begins just after one poll must
// therefore survive the next poll, two seconds later, to finish. Time is
// counted in polls, so the outcome does not depend on the wall clock.
//
// The test passes on the current dispatcher by asserting that the accepted
// restart is still pending after sixty modeled seconds. When observations stop
// preempting accepted work, or starvation is bounded, invert the final
// assertion: the restart must then complete within the bound.
func TestPeriodicObservationStarvesAcceptedRestart(t *testing.T) {
	const (
		pollInterval = 2 * time.Second
		bound        = time.Minute
	)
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
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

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

	list := prioritizedDaemonCommandRunner(func(context.Context, vmd.CommandInvocation) (int, error) {
		return 0, nil
	}, priority, nil, nil)
	completed := false
	preempted := 0
	for elapsed := pollInterval; elapsed <= bound && !completed; elapsed += pollInterval {
		var current attempt
		select {
		case current = <-attempts:
		case <-time.After(10 * time.Second):
			t.Fatalf("accepted restart was not attempted before the poll at %s", elapsed)
		}
		code, err := list(t.Context(), vmd.CommandInvocation{
			StateDir: directory, Arguments: []string{"vm", "ps"}, Configuration: config,
		})
		if err != nil || code != 0 {
			t.Fatalf("machine listing failed: exit %d, %v", code, err)
		}
		if current.ctx.Err() != nil {
			preempted++
			continue
		}
		close(current.complete)
		select {
		case <-restarted:
			completed = true
		case <-time.After(10 * time.Second):
			t.Fatal("uninterrupted restart attempt did not finish")
		}
	}

	verify, err := state.New(directory, config)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := verify.Resolve(t.Context(), host.ID)
	if closeErr := verify.Close(); closeErr != nil {
		t.Fatal(closeErr)
	}
	if err != nil {
		t.Fatal(err)
	}
	if saved.BootIntent == nil {
		t.Fatal("force restart was acknowledged without a saved boot intent")
	}
	if completed {
		t.Fatalf("restart completed after %d preempted attempts; the dispatcher no longer starves accepted restarts, so invert this assertion", preempted)
	}
	if want := int(bound / pollInterval); preempted != want {
		t.Fatalf("preempted attempts = %d, want %d: one per machine listing", preempted, want)
	}
}
