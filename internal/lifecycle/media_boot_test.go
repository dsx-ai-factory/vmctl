// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
)

type gatedMediaBackend struct {
	fakeBackend
	store               *state.Store
	beforeErr, afterErr error
	starts, kills       int
	alive               bool
	beforeCommit        func(context.Context) error
}

func (b *gatedMediaBackend) PrepareStart(_ context.Context, _ domain.Machine, _ domain.NetworkAttachment, options backend.StartOptions) (*domain.Runtime, error) {
	return &domain.Runtime{Generation: fmt.Sprintf("generation-%d", b.starts+1), Phase: domain.RuntimePrepared,
		PIDFile: "/runtime/qemu.pid", QMPPath: "/runtime/qmp.sock", Accelerator: options.Accelerator}, nil
}
func (b *gatedMediaBackend) StartWithBootGate(ctx context.Context, machine domain.Machine, _ domain.NetworkAttachment, _ backend.StartOptions, commit func(context.Context) error) (*domain.Runtime, error) {
	b.starts++
	b.startMachines = append(b.startMachines, machine)
	if b.beforeErr != nil {
		return nil, b.beforeErr
	}
	if b.beforeCommit != nil {
		if err := b.beforeCommit(ctx); err != nil {
			return nil, err
		}
	}
	if err := commit(ctx); err != nil {
		return nil, err
	}
	saved, err := b.store.Resolve(ctx, machine.ID)
	if err != nil {
		return nil, err
	}
	if saved.MediaBootAttempt == nil || saved.MediaBootAttempt.State != domain.MediaBootUncertain || saved.MediaBootAttempt.Generation != machine.Runtime.Generation {
		return nil, errors.New("execution was granted without a durable attempt")
	}
	if saved.Restart == nil && saved.PendingMediaBoot != nil || saved.Restart != nil && saved.Restart.MediaBoot != nil {
		return nil, errors.New("execution was granted with replayable media intent")
	}
	if b.afterErr != nil {
		return nil, b.afterErr
	}
	runtime := *machine.Runtime
	runtime.Phase = domain.RuntimeRunning
	return &runtime, nil
}
func (b *gatedMediaBackend) Alive(context.Context, domain.Machine) (bool, error) { return b.alive, nil }
func (b *gatedMediaBackend) RuntimeLaunchPresent(context.Context, domain.Machine) (bool, error) {
	return false, nil
}
func (b *gatedMediaBackend) RuntimeIdentity(context.Context, domain.Machine) (domain.ProcessIdentity, bool, error) {
	return domain.ProcessIdentity{PID: 42, StartTime: 100, HostBootID: "host"}, b.alive, nil
}
func (b *gatedMediaBackend) Kill(context.Context, domain.Machine) error {
	b.kills++
	b.alive = false
	return nil
}

func newMediaLifecycle(t *testing.T) (*state.Store, *gatedMediaBackend, MachineService) {
	t.Helper()
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	for _, machine := range []domain.Machine{
		{ID: "bmc", Name: "bmc", State: domain.MachineStopped},
		{ID: "target", Name: "node", State: domain.MachineStopped},
	} {
		if err := store.Add(t.Context(), machine); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.ConfigurePowerBinding(t.Context(), "bmc", "target", time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	volume := domain.Volume{ID: "installer", Name: "installer", Type: domain.VolumeTypeMedia,
		Path: filepath.Join(store.Dir(), "volumes", "installer", "disk.raw"), SizeBytes: 4096,
		Phase: domain.VolumeReady, ContentSHA256: strings.Repeat("a", 64), OwnerBMCMachineID: "bmc", OwnerTargetID: "target", CreatedAt: time.Unix(1, 0)}
	if err := store.AddVolume(t.Context(), volume); err != nil {
		t.Fatal(err)
	}
	if _, err := store.InsertMediaVolume(t.Context(), "bmc", "target", volume.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Update(t.Context(), "target", func(m *domain.Machine) error {
		m.PendingMediaBoot = &domain.MediaBootSelection{MediaID: volume.ID, SHA256: volume.ContentSHA256, BMCID: "bmc"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	runtime := &gatedMediaBackend{store: store}
	service := NewMachineService(store, nil, runtime, nil)
	return store, runtime, service
}

func TestMediaBootConsumptionAndPreExecutionFailure(t *testing.T) {
	failure := errors.New("injected start failure")
	for _, stage := range []string{"success", "before execution", "uncertain resume"} {
		t.Run(stage, func(t *testing.T) {
			store, runtime, service := newMediaLifecycle(t)
			if stage == "before execution" {
				runtime.beforeErr = failure
			}
			if stage == "uncertain resume" {
				runtime.afterErr = failure
			}
			_, err := service.Start(t.Context(), "target")
			if stage == "success" {
				if err != nil {
					t.Fatal(err)
				}
			} else if !errors.Is(err, failure) {
				t.Fatalf("error lost cause: %v", err)
			}
			saved, err := store.Resolve(t.Context(), "target")
			if err != nil {
				t.Fatal(err)
			}
			if len(saved.Volumes) != 1 || !saved.Volumes[0].ReadOnly {
				t.Fatal("boot operation changed insertion")
			}
			switch stage {
			case "success":
				if saved.PendingMediaBoot != nil || saved.MediaBootAttempt.State != domain.MediaBootStarted || saved.State != domain.MachineRunning {
					t.Fatalf("saved = %#v", saved)
				}
			case "before execution":
				if saved.PendingMediaBoot == nil || saved.MediaBootAttempt != nil || saved.Runtime != nil {
					t.Fatalf("pre-execution intent lost: %#v", saved)
				}
				runtime.beforeErr = nil
				if _, err := service.Start(t.Context(), "target"); err != nil {
					t.Fatal(err)
				}
			case "uncertain resume":
				if saved.PendingMediaBoot != nil || saved.MediaBootAttempt.State != domain.MediaBootUncertain {
					t.Fatalf("uncertain attempt replayable: %#v", saved)
				}
				if _, err := service.Start(t.Context(), "target"); err == nil || !strings.Contains(err.Error(), "media boot start outcome is uncertain") {
					t.Fatalf("uncertain retry = %v", err)
				}
				if runtime.starts != 1 {
					t.Fatal("uncertain boot replayed")
				}
				if _, err := service.Kill(t.Context(), "target"); err != nil {
					t.Fatal(err)
				}
			}
		})
	}
}

func TestMediaRestartKeepsLaterSelectionAndCanRearmSameContent(t *testing.T) {
	store, runtime, service := newMediaLifecycle(t)
	if _, err := store.Update(t.Context(), "target", func(m *domain.Machine) error {
		m.Restart = &domain.MachineRestart{MediaBoot: m.PendingMediaBoot}
		m.PendingMediaBoot = nil
		m.PendingBootOnceNetwork = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	restarted, err := service.ReconcileRestart(t.Context(), "target")
	if err != nil {
		t.Fatal(err)
	}
	if restarted.Restart != nil || !restarted.PendingBootOnceNetwork || restarted.MediaBootAttempt.State != domain.MediaBootStarted {
		t.Fatalf("later selection lost: %#v", restarted)
	}
	if len(runtime.startMachines) != 1 || runtime.startMachines[0].PendingMediaBoot.MediaID != "installer" || runtime.startMachines[0].PendingBootOnceNetwork {
		t.Fatalf("wrong launch: %#v", runtime.startMachines)
	}
	if _, err := store.Update(t.Context(), "target", func(m *domain.Machine) error {
		m.PendingBootOnceNetwork = false
		m.PendingMediaBoot = &m.MediaBootAttempt.Selection
		m.State, m.Runtime = domain.MachineStopped, nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	rearmed, err := service.Start(t.Context(), "target")
	if err != nil {
		t.Fatal(err)
	}
	if runtime.starts != 2 || rearmed.PendingMediaBoot != nil || rearmed.MediaBootAttempt.Generation != "generation-2" {
		t.Fatalf("rearm failed: %#v", rearmed)
	}
}

func TestMediaRestartRecoveryBeforeAndAfterExecutionGate(t *testing.T) {
	for _, committed := range []bool{false, true} {
		t.Run(fmt.Sprint(committed), func(t *testing.T) {
			store, runtime, service := newMediaLifecycle(t)
			if _, err := store.Update(t.Context(), "target", func(m *domain.Machine) error {
				m.Restart = &domain.MachineRestart{MediaBoot: m.PendingMediaBoot}
				m.PendingMediaBoot = nil
				m.PendingBootOnceNetwork = true
				m.Runtime = &domain.Runtime{Generation: "interrupted", Phase: domain.RuntimeLaunching, PIDFile: "/runtime/qemu.pid", QMPPath: "/runtime/qmp.sock"}
				if committed {
					m.MediaBootAttempt = &domain.MediaBootAttempt{Selection: *m.Restart.MediaBoot, Generation: "interrupted", State: domain.MediaBootUncertain}
					m.Restart.MediaBoot = nil
				}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			runtime.alive = true
			recovered, err := service.ReconcileRestart(t.Context(), "target")
			if committed {
				if err == nil || runtime.starts != 0 || runtime.kills != 0 {
					t.Fatalf("uncertain recovery replayed: %v", err)
				}
				if _, err := service.RequestRestart(t.Context(), "target", true); err == nil || !strings.Contains(err.Error(), "media boot start outcome is uncertain") {
					t.Fatalf("controller reset accepted an uncertain attempt: %v", err)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				if runtime.kills != 1 || runtime.starts != 1 || !recovered.PendingBootOnceNetwork || recovered.MediaBootAttempt.State != domain.MediaBootStarted {
					t.Fatalf("recovery = %#v, starts=%d kills=%d", recovered, runtime.starts, runtime.kills)
				}
			}
		})
	}
}

func TestMediaRestartCancellationRestoresUnconsumedSelection(t *testing.T) {
	for _, laterNetwork := range []bool{false, true} {
		t.Run(fmt.Sprint(laterNetwork), func(t *testing.T) {
			store, _, service := newMediaLifecycle(t)
			if _, err := store.Update(t.Context(), "target", func(m *domain.Machine) error {
				m.Restart = &domain.MachineRestart{MediaBoot: m.PendingMediaBoot}
				m.PendingMediaBoot = nil
				m.PendingBootOnceNetwork = laterNetwork
				m.Runtime = &domain.Runtime{Generation: "paused", Phase: domain.RuntimeLaunching}
				return nil
			}); err != nil {
				t.Fatal(err)
			}
			canceled, err := service.clearRestartIntent(t.Context(), "target", false)
			if err != nil {
				t.Fatal(err)
			}
			if canceled.Restart != nil || canceled.PendingBootOnceNetwork != laterNetwork || (canceled.PendingMediaBoot != nil) == laterNetwork {
				t.Fatalf("cancel = %#v", canceled)
			}
		})
	}
}

func TestMediaBootLaunchRevalidatesEjectedIdentity(t *testing.T) {
	store, runtime, service := newMediaLifecycle(t)
	if _, err := store.EjectMediaVolume(t.Context(), "bmc", "target", "installer"); err != nil {
		t.Fatal(err)
	}
	if _, err := service.Start(t.Context(), "target"); err == nil || !strings.Contains(err.Error(), "selected boot media is no longer inserted") {
		t.Fatalf("start error = %v", err)
	}
	if runtime.starts != 0 {
		t.Fatal("launched without selected media")
	}
}
