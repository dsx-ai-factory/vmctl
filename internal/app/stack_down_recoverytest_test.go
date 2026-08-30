// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build recoverytest

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	qemubackend "github.com/nvidia-dev/vmctl/internal/backend/qemu"
	toolqemu "github.com/nvidia-dev/vmctl/internal/clients/qemu"
	qemudry "github.com/nvidia-dev/vmctl/internal/clients/qemu/dryrun"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/internal/lifecycle"
	vmstack "github.com/nvidia-dev/vmctl/internal/stack"
	"github.com/nvidia-dev/vmctl/internal/state"
)

const stackDownDeadlineMachineID = "bb000000-0000-4000-8000-000000000022"

// TestStackDownRemovesQEMUOverlayWhenShutdownFinishesAtDeadline verifies that
// stack teardown continues after QEMU applies shutdown at the transition
// deadline and lifecycle durably records the machine as stopped.
func TestStackDownRemovesQEMUOverlayWhenShutdownFinishesAtDeadline(t *testing.T) {
	store := state.MustNew(t.TempDir())
	machineDirectory := filepath.Join(store.Dir(), "machines", stackDownDeadlineMachineID)
	if err := os.MkdirAll(machineDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	overlayPath := filepath.Join(machineDirectory, "disk.qcow2")
	if err := os.WriteFile(overlayPath, []byte("reproduction overlay"), 0o600); err != nil {
		t.Fatal(err)
	}
	machine := domain.Machine{
		ID: stackDownDeadlineMachineID, Name: "node", Stack: "demo",
		DiskPath: overlayPath, Arch: "x86_64", CPUs: 2, MemoryMiB: 1024,
		State: domain.MachineStopped,
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}

	dryRuntime := qemudry.New(t.TempDir())
	scriptedRuntime := qemudry.NewScripted(dryRuntime, qemudry.ResponseScript{})
	provider := qemubackend.NewWithClient(scriptedRuntime)
	machines := lifecycle.NewMachineService(store, nil, provider, nil)
	if _, err := machines.Start(t.Context(), machine.ID); err != nil {
		t.Fatal(err)
	}

	stackRuntime := NewStackRuntime(StackRuntimeConfig{
		Store: store,
		StopMachine: func(ctx context.Context, target string) (domain.Machine, error) {
			transitionCtx, cancelTransition := context.WithTimeout(ctx, 20*time.Millisecond)
			defer cancelTransition()
			return machines.Stop(transitionCtx, target)
		},
		KillMachine:    machines.Kill,
		DestroyMachine: machines.Destroy,
	})
	stacks := vmstack.NewStackService(store, stackRuntime)
	config := vmstack.Config{Name: "demo", VMs: map[string]vmstack.VMConfig{"node": {}}}

	scriptedRuntime.AddResponses(qemudry.ResponseScript{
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

	if _, err := stacks.Down(t.Context(), config, vmstack.DownOptions{}); err != nil {
		t.Fatalf("Down(): %v", err)
	}
	if err := scriptedRuntime.VerifyResponsesConsumed(); err != nil {
		t.Fatal(err)
	}

	observedRuntime := dryRuntime.Machines()[machine.ID]
	if observedRuntime.State != toolqemu.RuntimeStopped {
		t.Fatalf("QEMU runtime after stack down = %#v, want stopped", observedRuntime)
	}
	if _, err := store.Resolve(t.Context(), machine.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("machine after stack down resolve error = %v, want not found", err)
	}
	if _, err := os.Stat(machineDirectory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("machine storage after stack down stat error = %v, want not found", err)
	}
}
