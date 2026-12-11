// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package lifecycle

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
)

// Every entry point that changes a machine's power advances its power
// generation; a request that is refused or has nothing to do leaves it alone.
func TestPowerGenerationAdvancesFromEveryEntryPoint(t *testing.T) {
	allow := func(context.Context) error { return nil }
	revoked := errors.New("revoked")
	bmcOperation := func(t *testing.T, store *state.Store, action domain.PowerAction) domain.PowerOperation {
		t.Helper()
		now := time.Now()
		op := domain.PowerOperation{ID: "bmc-request", SourceBMCMachineID: "target", TargetMachineID: "target", Action: action,
			Status: domain.PowerOperationAccepted, Phase: "accepted", CreatedAt: now, UpdatedAt: now}
		if err := store.AddPowerOperation(t.Context(), op); err != nil {
			t.Fatal(err)
		}
		return op
	}
	type act func(*testing.T, *state.Store, MachineService) error
	tests := []struct {
		name     string
		running  bool
		act      act
		advances bool
		commands string
		refused  bool
	}{
		{name: "command start", act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.Start(t.Context(), "target")
			return err
		}, advances: true, commands: "start"},
		{name: "command stop", running: true, act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.Stop(t.Context(), "target")
			return err
		}, advances: true, commands: "stop"},
		{name: "command force stop", running: true, act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.Kill(t.Context(), "target")
			return err
		}, advances: true, commands: "kill"},
		{name: "command restart", running: true, act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.Restart(t.Context(), "target", true)
			return err
		}, advances: true, commands: "kill,start"},
		{name: "command start of a running machine is refused", running: true, act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.Start(t.Context(), "target")
			return err
		}, refused: true},
		{name: "command stop of a stopped machine has nothing to do", act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.Stop(t.Context(), "target")
			return err
		}},
		{name: "command pause is not a power transition", running: true, act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.Freeze(t.Context(), "target")
			return err
		}, commands: "freeze"},

		{name: "management power on", act: func(t *testing.T, store *state.Store, s MachineService) error {
			op := bmcOperation(t, store, domain.PowerActionOn)
			if _, err := s.RequestStart(t.Context(), "target", op.ID); err != nil {
				return err
			}
			_, err := s.ReconcileRestart(t.Context(), "target")
			return err
		}, advances: true, commands: "start"},
		{name: "management force off", running: true, act: func(t *testing.T, store *state.Store, s MachineService) error {
			_, err := s.ApplyShutdownOperation(t.Context(), bmcOperation(t, store, domain.PowerActionForceOff))
			return err
		}, advances: true, commands: "kill"},
		{name: "management graceful shutdown", running: true, act: func(t *testing.T, store *state.Store, s MachineService) error {
			_, err := s.ApplyShutdownOperation(t.Context(), bmcOperation(t, store, domain.PowerActionGracefulShutdown))
			return err
		}, advances: true, commands: "stop"},
		{name: "management force restart", running: true, act: func(t *testing.T, store *state.Store, s MachineService) error {
			op := bmcOperation(t, store, domain.PowerActionForceRestart)
			if _, err := s.RequestPowerRestart(t.Context(), "target", true, "original", op.ID); err != nil {
				return err
			}
			_, err := s.ReconcileRestart(t.Context(), "target")
			return err
		}, advances: true, commands: "kill,start"},
		{name: "management force off of a stopped machine has nothing to do", act: func(t *testing.T, store *state.Store, s MachineService) error {
			_, err := s.ApplyShutdownOperation(t.Context(), bmcOperation(t, store, domain.PowerActionForceOff))
			return err
		}},

		{name: "device power on", act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.EnsureDeviceOn(t.Context(), "target", allow)
			return err
		}, advances: true, commands: "start"},
		{name: "device reset", running: true, act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.UseDeviceMachine(t.Context(), "target", allow, "reset", nil)
			return err
		}, advances: true, commands: "kill,start"},
		{name: "device power off", running: true, act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.UseDeviceMachine(t.Context(), "target", allow, "power_off", nil)
			return err
		}, advances: true, commands: "kill"},
		{name: "device power on of a running machine has nothing to do", running: true, act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.EnsureDeviceOn(t.Context(), "target", allow)
			return err
		}},
		{name: "device power off of a stopped machine has nothing to do", act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.UseDeviceMachine(t.Context(), "target", allow, "power_off", nil)
			return err
		}},
		{name: "device reset without authority is refused", running: true, act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.UseDeviceMachine(t.Context(), "target", func(context.Context) error { return revoked }, "reset", nil)
			return err
		}, refused: true},
		{name: "device reset of a stopped machine is refused", act: func(t *testing.T, _ *state.Store, s MachineService) error {
			_, err := s.UseDeviceMachine(t.Context(), "target", allow, "reset", nil)
			return err
		}, refused: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := state.MustNew(t.TempDir())
			t.Cleanup(func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			})
			machine := domain.Machine{ID: "target", Name: "target", State: domain.MachineStopped}
			if test.running {
				machine.State = domain.MachineRunning
				machine.Runtime = &domain.Runtime{Generation: "original", Phase: domain.RuntimeRunning, QMPPath: "/qmp"}
			}
			if err := store.Add(t.Context(), machine); err != nil {
				t.Fatal(err)
			}
			before, err := store.MachineByID(t.Context(), "target")
			if err != nil {
				t.Fatal(err)
			}
			runtime := &fakeBackend{}
			err = test.act(t, store, NewMachineService(store, nil, runtime, nil))
			if test.refused != (err != nil) {
				t.Fatalf("error = %v, want refused=%v", err, test.refused)
			}
			after, err := store.MachineByID(t.Context(), "target")
			if err != nil {
				t.Fatal(err)
			}
			if got := join(runtime.commands); got != test.commands {
				t.Fatalf("runtime commands = %q, want %q", got, test.commands)
			}
			if advanced := after.PowerGeneration > before.PowerGeneration; advanced != test.advances || after.PowerGeneration < before.PowerGeneration {
				t.Fatalf("power generation went from %d to %d, want advance=%v", before.PowerGeneration, after.PowerGeneration, test.advances)
			}
		})
	}
}

// The count is committed before the runtime is touched: a stop that fails
// after it began is still counted, because it may have changed power.
func TestPowerGenerationCountsAFailedStop(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := store.Add(t.Context(), domain.Machine{ID: "target", Name: "target", State: domain.MachineRunning,
		Runtime: &domain.Runtime{Generation: "original", Phase: domain.RuntimeRunning, QMPPath: "/qmp"}}); err != nil {
		t.Fatal(err)
	}
	before, err := store.MachineByID(t.Context(), "target")
	if err != nil {
		t.Fatal(err)
	}
	failed := errors.New("QEMU did not answer")
	runtime := &failingKillBackend{err: failed, store: store, t: t}
	if _, err := NewMachineService(store, nil, runtime, nil).Kill(t.Context(), "target"); !errors.Is(err, failed) {
		t.Fatalf("kill error = %v", err)
	}
	if runtime.duringKill <= before.PowerGeneration {
		t.Fatalf("power generation was %d while the runtime was being stopped, want more than %d", runtime.duringKill, before.PowerGeneration)
	}
	after, err := store.MachineByID(t.Context(), "target")
	if err != nil {
		t.Fatal(err)
	}
	if after.PowerGeneration < runtime.duringKill {
		t.Fatalf("power generation fell from %d to %d", runtime.duringKill, after.PowerGeneration)
	}
}

type failingKillBackend struct {
	fakeBackend
	err        error
	store      *state.Store
	t          *testing.T
	duringKill int64
}

func (b *failingKillBackend) Kill(ctx context.Context, _ domain.Machine) error {
	machine, err := b.store.MachineByID(ctx, "target")
	if err != nil {
		b.t.Error(err)
	}
	b.duringKill = machine.PowerGeneration
	return b.err
}

// A power request is counted when it is carried out, not when it is accepted:
// accepting a restart, and discarding it for a forced stop before it began,
// leave the count alone. Only the forced stop that then runs is counted.
func TestPowerGenerationIgnoresAcceptedAndDiscardedRequests(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := store.Add(t.Context(), domain.Machine{ID: "target", Name: "target", State: domain.MachineRunning,
		Runtime: &domain.Runtime{Generation: "original", Phase: domain.RuntimeRunning, QMPPath: "/qmp"}}); err != nil {
		t.Fatal(err)
	}
	generation := func() int64 {
		t.Helper()
		machine, err := store.MachineByID(t.Context(), "target")
		if err != nil {
			t.Fatal(err)
		}
		return machine.PowerGeneration
	}
	runtime := &fakeBackend{}
	service := NewMachineService(store, nil, runtime, nil)
	initial := generation()
	now := time.Now()
	restart := domain.PowerOperation{ID: "restart", SourceBMCMachineID: "target", TargetMachineID: "target", Action: domain.PowerActionForceRestart,
		Status: domain.PowerOperationAccepted, Phase: "accepted", CreatedAt: now, UpdatedAt: now, InitialRuntimeGeneration: "original"}
	if err := store.AddPowerOperation(t.Context(), restart); err != nil {
		t.Fatal(err)
	}
	accepted, err := service.RequestPowerRestart(t.Context(), "target", true, "original", restart.ID)
	if err != nil || accepted.BootIntent == nil {
		t.Fatalf("accepted restart = %+v, %v", accepted, err)
	}
	if got := generation(); got != initial {
		t.Fatalf("accepting a restart moved the power generation from %d to %d", initial, got)
	}
	forceOff := domain.PowerOperation{ID: "force-off", SourceBMCMachineID: "target", TargetMachineID: "target", Action: domain.PowerActionForceOff,
		Status: domain.PowerOperationAccepted, Phase: "accepted", CreatedAt: now.Add(time.Second), UpdatedAt: now.Add(time.Second)}
	if err := store.ReplacePowerOperation(t.Context(), restart.ID, forceOff); err != nil {
		t.Fatal(err)
	}
	discarded, err := store.MachineByID(t.Context(), "target")
	if err != nil || discarded.BootIntent != nil || discarded.PowerGeneration != initial || len(runtime.commands) != 0 {
		t.Fatalf("discarded restart = intent %v generation %d commands %v, %v; want no intent and generation %d", discarded.BootIntent, discarded.PowerGeneration, runtime.commands, err, initial)
	}
	stopped, err := service.ApplyShutdownOperation(t.Context(), forceOff)
	if err != nil || stopped.State != domain.MachineStopped || join(runtime.commands) != "kill" {
		t.Fatalf("forced stop = %+v commands %v, %v", stopped, runtime.commands, err)
	}
	if got := generation(); got <= initial {
		t.Fatalf("the forced stop left the power generation at %d", got)
	}
}
