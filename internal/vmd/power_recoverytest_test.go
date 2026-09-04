// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build recoverytest

package vmd

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/lifecycle"
	"github.com/nvidia-dev/vmctl/internal/reconcile"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

type powerTimeoutRuntime struct {
	startEntered     chan struct{}
	launchPresent    atomic.Bool
	alive            atomic.Bool
	targetID         string
	runtime          domain.Runtime
	replacementKills atomic.Int32
}

func newPowerTimeoutRuntime() *powerTimeoutRuntime {
	return &powerTimeoutRuntime{
		startEntered: make(chan struct{}),
		targetID:     "target-id",
		runtime: domain.Runtime{
			Generation: "replacement-generation", Phase: domain.RuntimeRunning,
			PIDFile: "/runtime/replacement/qemu.pid", QMPPath: "/runtime/replacement/qmp.sock",
			PID: 4242, ProcessStartTime: 73, HostBootID: "host-boot", BootID: "replacement-boot",
		},
	}
}

func (r *powerTimeoutRuntime) PrepareStart(context.Context, domain.Machine, domain.NetworkAttachment, backend.StartOptions) (*domain.Runtime, error) {
	runtime := r.runtime
	runtime.Phase = domain.RuntimePrepared
	runtime.PID = 0
	runtime.ProcessStartTime = 0
	runtime.HostBootID = ""
	return &runtime, nil
}

func (r *powerTimeoutRuntime) Start(ctx context.Context, _ domain.Machine, _ domain.NetworkAttachment, _ backend.StartOptions) (*domain.Runtime, error) {
	close(r.startEntered)
	<-ctx.Done()
	r.launchPresent.Store(true)
	return nil, ctx.Err()
}

func (*powerTimeoutRuntime) Stop(context.Context, domain.Machine) error { return nil }

func (r *powerTimeoutRuntime) Kill(_ context.Context, machine domain.Machine) error {
	if machine.Runtime != nil && machine.Runtime.Generation == r.runtime.Generation {
		r.replacementKills.Add(1)
		r.launchPresent.Store(false)
		r.alive.Store(false)
	}
	return nil
}

func (*powerTimeoutRuntime) Freeze(context.Context, domain.Machine) error { return nil }

func (*powerTimeoutRuntime) Unfreeze(context.Context, domain.Machine) error { return nil }

func (r *powerTimeoutRuntime) Alive(_ context.Context, machine domain.Machine) (bool, error) {
	if machine.ID != r.targetID {
		return true, nil
	}
	return r.alive.Load(), nil
}

func (r *powerTimeoutRuntime) RuntimeIdentity(_ context.Context, machine domain.Machine) (domain.ProcessIdentity, bool, error) {
	if machine.ID != r.targetID && machine.Runtime != nil {
		return domain.ProcessIdentity{
			PID: machine.Runtime.PID, StartTime: machine.Runtime.ProcessStartTime, HostBootID: machine.Runtime.HostBootID,
		}, true, nil
	}
	if !r.alive.Load() {
		return domain.ProcessIdentity{}, false, nil
	}
	return domain.ProcessIdentity{PID: r.runtime.PID, StartTime: r.runtime.ProcessStartTime, HostBootID: r.runtime.HostBootID}, true, nil
}

func (r *powerTimeoutRuntime) RuntimeLaunchPresent(context.Context, domain.Machine) (bool, error) {
	return r.launchPresent.Load(), nil
}

func (r *powerTimeoutRuntime) DiscoverRuntimes(_ context.Context, machine domain.Machine) ([]backend.RuntimeDiscovery, error) {
	if machine.ID != r.targetID || !r.alive.Load() {
		return nil, nil
	}
	return []backend.RuntimeDiscovery{{Runtime: r.runtime, Alive: true}}, nil
}

func (r *powerTimeoutRuntime) completeLaunch() {
	r.launchPresent.Store(false)
	r.alive.Store(true)
}

type lifecyclePowerExecutor struct {
	store   *state.Store
	service lifecycle.MachineService
}

func (e lifecyclePowerExecutor) Inspect(ctx context.Context, _, target string, _ vmdconfig.VMDConfig) (domain.Machine, error) {
	return e.store.Resolve(ctx, target)
}

func (e lifecyclePowerExecutor) Apply(ctx context.Context, _, target, action string, _ vmdconfig.VMDConfig) error {
	force := action == "ForceRestart"
	_, err := e.service.Restart(ctx, target, force)
	return err
}

func TestPowerBrokerRestartTimeoutRetainsQEMULaunchForRecovery(t *testing.T) {
	for _, action := range []string{"GracefulRestart", "ForceRestart"} {
		t.Run(action, func(t *testing.T) {
			directory := t.TempDir()
			store := state.MustNew(directory)
			t.Cleanup(func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			})
			bmc := domain.Machine{
				ID: "bmc-id", Name: "bmc", VsockCID: 88, State: domain.MachineRunning,
				Runtime: &domain.Runtime{
					Generation: "bmc-generation", Phase: domain.RuntimeRunning,
					PIDFile: "/runtime/bmc/qemu.pid", QMPPath: "/runtime/bmc/qmp.sock",
					PID: 4040, ProcessStartTime: 70, HostBootID: "host-boot",
				},
			}
			target := domain.Machine{
				ID: "target-id", Name: "target", State: domain.MachineRunning,
				Runtime: &domain.Runtime{
					Generation: "original-generation", Phase: domain.RuntimeRunning,
					PIDFile: "/runtime/original/qemu.pid", QMPPath: "/runtime/original/qmp.sock",
					PID: 4141, ProcessStartTime: 72, HostBootID: "host-boot",
				},
			}
			if err := store.Add(t.Context(), bmc); err != nil {
				t.Fatal(err)
			}
			if err := store.Add(t.Context(), target); err != nil {
				t.Fatal(err)
			}
			if err := store.ConfigurePowerBinding(t.Context(), bmc.ID, target.ID, time.Now()); err != nil {
				t.Fatal(err)
			}
			runtime := newPowerTimeoutRuntime()
			config := vmdconfig.Default()
			config.PowerRequestTimeout = 500 * time.Millisecond
			executor := lifecyclePowerExecutor{
				store: store, service: lifecycle.NewMachineService(store, nil, runtime, nil, config),
			}
			broker := &PowerBroker{
				Registry: fixedStateRegistry{directories: []string{directory}, configuration: config},
				Executor: executor,
			}

			_, restartErr := broker.Apply(t.Context(), bmc.VsockCID, action)
			if !errors.Is(restartErr, context.DeadlineExceeded) {
				t.Fatalf("Apply(%s) error = %v, want registered BMC power-request timeout", action, restartErr)
			}
			select {
			case <-runtime.startEntered:
			default:
				t.Fatalf("Apply(%s) timed out before replacement QEMU launch began", action)
			}
			pending, err := store.Resolve(t.Context(), target.ID)
			if err != nil {
				t.Fatal(err)
			}
			if pending.State != domain.MachineStopped || pending.Runtime == nil || pending.Restart == nil ||
				pending.Runtime.Generation != runtime.runtime.Generation || pending.Runtime.Phase != domain.RuntimeLaunching {
				t.Errorf("machine after timed-out BMC %s = %#v, want stopped with launching replacement runtime", action, pending)
			}

			runtime.completeLaunch()
			reconciler := reconcile.New(store, nil, runtime)
			reconciler.Restart = func(ctx context.Context, target string) error {
				_, err := executor.service.ReconcileRestart(ctx, target)
				return err
			}
			if err := reconciler.Reconcile(t.Context()); err != nil {
				t.Fatalf("reconcile after timed-out BMC %s: %v", action, err)
			}
			recovered, err := store.Resolve(t.Context(), target.ID)
			if err != nil {
				t.Fatal(err)
			}
			if recovered.State != domain.MachineRunning || recovered.Runtime == nil || recovered.Restart != nil || !runtime.alive.Load() {
				t.Fatalf("machine after BMC timeout recovery = %#v, QEMU alive = %t", recovered, runtime.alive.Load())
			}
			if kills := runtime.replacementKills.Load(); kills != 0 {
				t.Fatalf("reconciliation killed the BMC replacement runtime %d times", kills)
			}
		})
	}
}
