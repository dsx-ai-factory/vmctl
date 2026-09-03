// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build recoverytest

package app

import (
	"context"
	"errors"
	"testing"
	"time"

	qemubackend "github.com/nvidia-dev/vmctl/internal/backend/qemu"
	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	qemudry "github.com/nvidia-dev/vmctl/internal/clients/qemu/dryrun"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/lifecycle"
	"github.com/nvidia-dev/vmctl/internal/reconcile"
	"github.com/nvidia-dev/vmctl/internal/recoverymatrix"
	"github.com/nvidia-dev/vmctl/internal/state"
)

const restartRecoveryMachineID = "bb000000-0000-4000-8000-000000000021"

type restartRecoveryFixture struct {
	store    *state.Store
	runtime  *qemudry.Client
	scripted *qemudry.ScriptedClient
	service  MachineService
}

func newRestartRecoveryFixture(t *testing.T) restartRecoveryFixture {
	t.Helper()
	store := state.MustNew(t.TempDir())
	machine := domain.Machine{
		ID: restartRecoveryMachineID, Name: "node", DiskPath: "/images/node.qcow2",
		Arch: "x86_64", CPUs: 2, MemoryMiB: 1024, MaxNICSlots: 4, State: domain.MachineStopped,
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	runtime := qemudry.New(t.TempDir())
	scripted := qemudry.NewScripted(runtime, qemudry.ResponseScript{})
	provider := qemubackend.NewWithClient(scripted)
	resources := lifecycle.NewMachineService(store, nil, provider, nil)
	if _, err := resources.Start(t.Context(), machine.ID); err != nil {
		t.Fatal(err)
	}
	reconciler := reconcile.New(store, nil, provider)
	service := NewMachineService(MachineServiceConfig{
		Reconcile:       reconciler.Reconcile,
		RestartResolved: resources.Restart,
		StartResolved:   resources.Start,
	})
	return restartRecoveryFixture{store: store, runtime: runtime, scripted: scripted, service: service}
}

func TestMachineStartRecoversInterruptedRestart(t *testing.T) {
	recoverymatrix.Exercise(t, recoverymatrix.Scenario[restartRecoveryFixture]{
		New:            newRestartRecoveryFixture,
		AttemptTimeout: 5 * time.Second,
		Run: func(ctx context.Context, fixture restartRecoveryFixture) error {
			_, err := fixture.service.Restart(ctx, RestartMachineRequest{Target: restartRecoveryMachineID})
			return err
		},
		Recover: func(ctx context.Context, fixture restartRecoveryFixture) error {
			_, err := fixture.service.Start(ctx, StartMachineRequest{Target: restartRecoveryMachineID})
			return err
		},
		AcceptRecoveryError: func(err error) bool { return errors.Is(err, lifecycle.ErrInvalidState) },
		Verify: func(t *testing.T, fixture restartRecoveryFixture) {
			t.Helper()
			machine, err := fixture.store.Resolve(t.Context(), restartRecoveryMachineID)
			if err != nil {
				t.Fatal(err)
			}
			runtime, exists := fixture.runtime.Machines()[restartRecoveryMachineID]
			if machine.State != domain.MachineRunning || machine.Runtime == nil || !exists || runtime.State != toolqemu.RuntimeRunning {
				t.Fatalf("saved machine = %#v; QEMU runtime = %#v, present = %t", machine, runtime, exists)
			}
		},
		WantPlan: []string{
			"update machine state", "request QEMU shutdown", "update machine state",
			"update machine state", "update machine state",
			"launch machine runtime", "start QEMU process", "update machine state",
		},
	})
}

func TestMachineStartRecoversRestartWhoseShutdownCompletesAtDeadline(t *testing.T) {
	fixture := newRestartRecoveryFixture(t)
	fixture.scripted.AddResponses(qemudry.ResponseScript{
		Stop: []qemudry.StopResponse{
			func(ctx context.Context, target toolqemu.Target, next func(context.Context, toolqemu.Target) error) error {
				<-ctx.Done()
				return errors.Join(ctx.Err(), next(context.WithoutCancel(ctx), target))
			},
		},
		RuntimeState: []qemudry.RuntimeStateResponse{
			func(ctx context.Context, _ toolqemu.Target, _ func(context.Context, toolqemu.Target) (toolqemu.RuntimeState, error)) (toolqemu.RuntimeState, error) {
				if err := ctx.Err(); err != nil {
					return "", err
				}
				return toolqemu.RuntimeStopped, nil
			},
		},
	})

	restartCtx, cancelRestart := context.WithTimeout(t.Context(), recoverymatrix.DefaultAttemptTimeout)
	_, restartErr := fixture.service.Restart(restartCtx, RestartMachineRequest{Target: restartRecoveryMachineID})
	cancelRestart()
	want := "machine stopped after the operation timed out\n" +
		"  machine: node\n" +
		"  saved state: stopped\n" +
		"  hint: run 'vm start node' if the machine should be running"
	if !errors.Is(restartErr, context.DeadlineExceeded) {
		t.Fatalf("Restart() error = %v, want context deadline exceeded", restartErr)
	}
	if restartErr.Error() != want {
		t.Fatalf("Restart() error = %q, want %q", restartErr, want)
	}
	if err := fixture.scripted.VerifyResponsesConsumed(); err != nil {
		t.Fatal(err)
	}

	stopped, err := fixture.store.Resolve(t.Context(), restartRecoveryMachineID)
	if err != nil {
		t.Fatal(err)
	}
	runtime := fixture.runtime.Machines()[restartRecoveryMachineID]
	if stopped.State != domain.MachineStopped || stopped.Runtime != nil || runtime.State != toolqemu.RuntimeStopped {
		t.Errorf("after timed-out restart: saved machine = %#v; QEMU runtime = %#v", stopped, runtime)
	}

	startCtx, cancelStart := context.WithTimeout(t.Context(), recoverymatrix.DefaultAttemptTimeout)
	started, startErr := fixture.service.Start(startCtx, StartMachineRequest{Target: restartRecoveryMachineID})
	cancelStart()
	if startErr != nil {
		t.Fatalf("Start() after timed-out restart: %v", startErr)
	}
	runtime = fixture.runtime.Machines()[restartRecoveryMachineID]
	if started.Machine.State != domain.MachineRunning || started.Machine.Runtime == nil || runtime.State != toolqemu.RuntimeRunning {
		t.Fatalf("after recovery start: saved machine = %#v; QEMU runtime = %#v", started.Machine, runtime)
	}
}
