// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

//go:build recoverytest

package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	qemubackend "github.com/NVIDIA/vmctl/internal/backend/qemu"
	toolqemu "github.com/NVIDIA/vmctl/internal/clients/qemu"
	qemudry "github.com/NVIDIA/vmctl/internal/clients/qemu/dryrun"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/identifier"
	"github.com/NVIDIA/vmctl/internal/lifecycle"
	runtimeprocess "github.com/NVIDIA/vmctl/internal/reconcile/process"
	vmstack "github.com/NVIDIA/vmctl/internal/stack"
	"github.com/NVIDIA/vmctl/internal/state"
	"github.com/NVIDIA/vmctl/internal/vmdconfig"
)

const stackDownDeadlineMachineID = "bb000000-0000-4000-8000-000000000022"

type vanishedPIDFileProcess struct{}

func (vanishedPIDFileProcess) Alive(string) (bool, error) { return false, nil }

func (vanishedPIDFileProcess) Wait(context.Context, string) error { return nil }

type acceptingControlMonitor struct {
	commands []string
}

func (m *acceptingControlMonitor) Execute(_ context.Context, _ string, command string) error {
	m.commands = append(m.commands, command)
	return nil
}

func (*acceptingControlMonitor) HumanMonitorCommand(context.Context, string, string) (string, error) {
	return "", nil
}

type durableIdentityProbe struct {
	identity runtimeprocess.Identity
	alive    bool
}

type stackDownDeadlineContext struct{ context.Context }

func (c stackDownDeadlineContext) Err() error {
	if c.Context.Err() == nil {
		return nil
	}
	return context.DeadlineExceeded
}

func newStackDownDeadlineContext(parent context.Context) (stackDownDeadlineContext, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	return stackDownDeadlineContext{Context: ctx}, cancel
}

func (p *durableIdentityProbe) Inspect(int) (runtimeprocess.Identity, error) {
	if !p.alive {
		return runtimeprocess.Identity{}, os.ErrNotExist
	}
	return p.identity, nil
}

// TestStackDownDoesNotDeleteMachineWhileQEMUIdentityRemainsAlive reproduces a
// teardown boundary where QEMU has removed its PID file but its durably saved
// process identity is still alive. Stack teardown must preserve the catalog
// and storage so a later stack down can finish cleanup.
func TestStackDownDoesNotDeleteMachineWhileQEMUIdentityRemainsAlive(t *testing.T) {
	const machineID = "bb000000-0000-4000-8000-000000000023"
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close stack-down recovery state: %v", err)
		}
	})
	machineDirectory := filepath.Join(store.Dir(), "machines", machineID)
	if err := os.MkdirAll(machineDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	overlayPath := filepath.Join(machineDirectory, "disk.qcow2")
	if err := os.WriteFile(overlayPath, []byte("reproduction overlay"), 0o600); err != nil {
		t.Fatal(err)
	}

	identity := runtimeprocess.Identity{PID: 4242, StartTime: 77, HostBootID: "host-boot"}
	machine := domain.Machine{
		ID: machineID, Name: "node", Stack: "demo",
		DiskPath: overlayPath, Arch: "x86_64", CPUs: 2, MemoryMiB: 1024,
		State: domain.MachineRunning,
		Runtime: &domain.Runtime{
			PIDFile: filepath.Join(t.TempDir(), "qemu.pid"), QMPPath: filepath.Join(t.TempDir(), "qmp.sock"),
			PID: identity.PID, ProcessStartTime: identity.StartTime, HostBootID: identity.HostBootID,
		},
	}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}

	monitor := &acceptingControlMonitor{}
	probe := &durableIdentityProbe{identity: identity, alive: true}
	client := &toolqemu.Live{
		Monitor: monitor, Process: vanishedPIDFileProcess{},
		InspectProcess: func(string) (runtimeprocess.Identity, bool, error) {
			return runtimeprocess.Identity{}, false, nil
		},
		InspectIdentity: probe.Inspect,
	}
	configTimeouts := vmdconfig.Default()
	configTimeouts.ForcedShutdownTimeout = 20 * time.Millisecond
	configTimeouts.RuntimeControlTimeout = 200 * time.Millisecond
	provider := qemubackend.NewWithClient(client, configTimeouts)
	machines := lifecycle.NewMachineService(store, nil, provider, nil, configTimeouts)
	stackRuntime := NewStackRuntime(StackRuntimeConfig{
		VMDConfig: configTimeouts, Store: store,
		KillMachine: machines.Kill, DestroyMachine: machines.Destroy,
	})
	stacks := vmstack.NewStackService(store, stackRuntime)
	config := vmstack.Config{Name: "demo", VMs: map[string]vmstack.VMConfig{"node": {}}}

	_, downErr := stacks.Down(t.Context(), config, vmstack.DownOptions{Force: true})
	if downErr == nil {
		t.Error("Down() error = nil, want live durable process identity to block teardown")
	}
	retained, resolveErr := store.Resolve(t.Context(), machine.ID)
	if resolveErr != nil {
		t.Errorf("machine after blocked stack down resolve error = %v, want retained registration", resolveErr)
	} else if retained.State != domain.MachineRunning || retained.Runtime == nil || retained.Runtime.PID != identity.PID {
		t.Errorf("machine after blocked stack down = %#v, want running registration with runtime identity", retained)
	}
	if _, err := os.Stat(overlayPath); err != nil {
		t.Errorf("machine storage after blocked stack down stat error = %v, want retained overlay", err)
	}
	if downErr == nil || resolveErr != nil {
		t.FailNow()
	}

	probe.alive = false
	if _, err := stacks.Down(t.Context(), config, vmstack.DownOptions{Force: true}); err != nil {
		t.Fatalf("retry Down(): %v", err)
	}
	if len(monitor.commands) != 2 || monitor.commands[0] != "quit" || monitor.commands[1] != "quit" {
		t.Errorf("QEMU control commands = %v, want [quit quit]", monitor.commands)
	}
	if _, err := store.Resolve(t.Context(), machine.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Errorf("machine after recovered stack down resolve error = %v, want not found", err)
	}
	if _, err := os.Stat(machineDirectory); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("machine storage after recovered stack down stat error = %v, want not found", err)
	}
}

// TestStackDownRemovesQEMUOverlayWhenShutdownFinishesAtDeadline verifies that
// stack teardown continues after QEMU applies shutdown at the transition
// deadline and lifecycle durably records the machine as stopped.
func TestStackDownRemovesQEMUOverlayWhenShutdownFinishesAtDeadline(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close stack-down deadline state: %v", err)
		}
	})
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

	var expireTransition context.CancelFunc
	stackRuntime := NewStackRuntime(StackRuntimeConfig{
		Store: store,
		StopMachine: func(ctx context.Context, target string) (domain.Machine, error) {
			transitionCtx, cancelTransition := newStackDownDeadlineContext(ctx)
			expireTransition = cancelTransition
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
				if expireTransition == nil {
					return errors.New("stack stop transition deadline is unavailable")
				}
				expireTransition()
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

// Forced teardown is the documented recovery path after a checkpoint boot
// fails. It must not attempt to replay that boot before deleting the stack.
func TestStackDownForceRemovesInterruptedCheckpointRestore(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	const id = "bb000000-0000-4000-8000-000000000024"
	machine := domain.Machine{ID: id, Name: "node", Stack: "checkpoint", State: domain.MachineStopped,
		BootIntent: &domain.BootIntent{ID: "restore", Lifetime: domain.BootOnce, Option: domain.BootOption{Source: domain.BootDisk}, RestoreExecution: "/saved/execution.bin", LeavePaused: true}}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	machines := lifecycle.NewMachineService(store, nil, nil, nil)
	runtime := NewStackRuntime(StackRuntimeConfig{Store: store, KillMachine: machines.Kill, DestroyMachine: machines.Destroy})
	stacks := vmstack.NewStackService(store, runtime)
	s := stackApplication{config: StackServiceConfig{Reconcile: machines.RecoverAll, DownResolved: stacks.Down}}
	if _, err := s.down(t.Context(), vmstack.Config{Name: "checkpoint", VMs: map[string]vmstack.VMConfig{"node": {}}}, vmstack.DownOptions{Force: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Resolve(t.Context(), id); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("partial restore remains: %v", err)
	}
}
