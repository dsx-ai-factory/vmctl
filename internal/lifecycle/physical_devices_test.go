// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package lifecycle

import (
	"errors"
	"testing"

	"github.com/NVIDIA/vmctl/internal/backend"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
)

type recordingPCI struct {
	plan    func([]domain.PhysicalDeviceAttachment) ([]domain.PhysicalDeviceAttachment, error)
	bind    func([]domain.PhysicalDeviceAttachment) error
	release func([]domain.PhysicalDeviceAttachment) error
}

func (p recordingPCI) Plan(d []domain.PhysicalDeviceAttachment) ([]domain.PhysicalDeviceAttachment, error) {
	if p.plan != nil {
		return p.plan(d)
	}
	return d, nil
}
func (p recordingPCI) Bind(d []domain.PhysicalDeviceAttachment) error {
	if p.bind != nil {
		return p.bind(d)
	}
	return nil
}
func (p recordingPCI) Release(d []domain.PhysicalDeviceAttachment) error {
	if p.release != nil {
		return p.release(d)
	}
	return nil
}
func physicalMachine() domain.Machine {
	return domain.Machine{ID: "machine", Name: "node", State: domain.MachineStopped, Runtime: &domain.Runtime{Generation: "prepared", Phase: domain.RuntimeLaunching, PIDFile: "/runtime/qemu.pid", QMPPath: "/runtime/qmp.sock"}, PhysicalDevices: []domain.PhysicalDeviceAttachment{{Name: "gpu", HostPCIAddress: "0000:41:00.0"}}}
}
func physicalStore(t *testing.T, m domain.Machine) *state.Store {
	t.Helper()
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := store.Add(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	return store
}
func TestPhysicalRestoreRecordIsDurableBeforeBinding(t *testing.T) {
	machine := physicalMachine()
	store := physicalStore(t, machine)
	bound := false
	host := recordingPCI{
		plan: func(d []domain.PhysicalDeviceAttachment) ([]domain.PhysicalDeviceAttachment, error) {
			d = append([]domain.PhysicalDeviceAttachment(nil), d...)
			d[0].RestoreUnbound = true
			d[0].DriverOverride = "original"
			d[0].RestoreBootID = "host-boot"
			return d, nil
		},
		bind: func(d []domain.PhysicalDeviceAttachment) error {
			saved, err := store.Resolve(t.Context(), machine.ID)
			if err != nil {
				return err
			}
			if !saved.PhysicalDevices[0].RestoreUnbound || saved.PhysicalDevices[0].DriverOverride != "original" || saved.PhysicalDevices[0].RestoreBootID != "host-boot" {
				t.Fatal("binding preceded durable restore record")
			}
			bound = true
			return nil
		},
	}
	service := transitionService{Store: store, PCI: host}
	machine, err := store.Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	updated, err := service.preparePhysicalDevices(t.Context(), machine)
	if err != nil {
		t.Fatal(err)
	}
	if !bound {
		t.Fatal("device was not bound")
	}
	cause := errors.New("cannot restore binding")
	host.release = func([]domain.PhysicalDeviceAttachment) error { return cause }
	if err := releasePhysicalDevices(t.Context(), store, updated, host); !errors.Is(err, cause) {
		t.Fatal(err)
	}
	saved, err := store.Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !saved.PhysicalDevices[0].RestoreUnbound || saved.PhysicalDevices[0].RestoreBootID != "host-boot" {
		t.Fatal("lost restore record after cleanup failure")
	}
	host.release = func([]domain.PhysicalDeviceAttachment) error { return nil }
	if err := releasePhysicalDevices(t.Context(), store, saved, host); err != nil {
		t.Fatal(err)
	}
	saved, err = store.Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if saved.PhysicalDevices[0].RestoreUnbound || saved.PhysicalDevices[0].DriverOverride != "" || saved.PhysicalDevices[0].RestoreBootID != "" {
		t.Fatal("restore record retained after cleanup")
	}
}
func TestRecoveryRestoresPhysicalBindingOnlyAfterProcessExit(t *testing.T) {
	for _, alive := range []bool{true, false} {
		t.Run(map[bool]string{true: "alive", false: "exited"}[alive], func(t *testing.T) {
			m := physicalMachine()
			m.State = domain.MachineRunning
			m.Runtime.Phase = domain.RuntimeRunning
			m.PhysicalDevices[0].RestoreUnbound = true
			m.Runtime.PID = 42
			m.Runtime.ProcessStartTime = 100
			m.Runtime.HostBootID = "host-boot"
			store := physicalStore(t, m)
			released := 0
			host := recordingPCI{release: func([]domain.PhysicalDeviceAttachment) error { released++; return nil }}
			observer := identityObserver{alive: alive, identity: domain.ProcessIdentity{PID: 42, StartTime: 100, HostBootID: "host-boot"}}
			recovery := newMachineRecovery(store, nil, observer)
			recovery.PCI = host
			if err := recovery.Reconcile(t.Context()); err != nil {
				t.Fatal(err)
			}
			saved, err := store.Resolve(t.Context(), m.ID)
			if err != nil {
				t.Fatal(err)
			}
			if alive && (released != 0 || !saved.PhysicalDevices[0].RestoreUnbound || saved.Runtime == nil) {
				t.Fatalf("released live device: %+v", saved)
			}
			if !alive && (released != 1 || saved.PhysicalDevices[0].RestoreUnbound || saved.Runtime != nil) {
				t.Fatalf("failed to release exited device: %+v", saved)
			}
		})
	}
}
func TestPendingRuntimeRecoveryRestoresPhysicalBinding(t *testing.T) {
	m := physicalMachine()
	m.PhysicalDevices[0].RestoreUnbound = true
	store := physicalStore(t, m)
	released := 0
	recovery := newMachineRecovery(store, nil, identityObserver{})
	recovery.PCI = recordingPCI{release: func([]domain.PhysicalDeviceAttachment) error { released++; return nil }}
	if err := recovery.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Resolve(t.Context(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if released != 1 || saved.Runtime != nil || saved.PhysicalDevices[0].RestoreUnbound {
		t.Fatalf("pending binding leaked: %+v", saved)
	}
}

func TestPhysicalRestoreBeforeRestartRuntimeIsCleared(t *testing.T) {
	for _, operation := range []string{"absent accepted boot", "restart shutdown"} {
		t.Run(operation, func(t *testing.T) {
			machine := physicalMachine()
			machine.PhysicalDevices[0].RestoreUnbound = true
			machine.BootIntent = &domain.BootIntent{ID: "accepted", Lifetime: domain.BootOnce, Option: domain.BootOption{Source: domain.BootDisk}, Accelerator: "auto", Force: true}
			execution := backend.BootAbsent
			if operation == "restart shutdown" {
				machine.State = domain.MachineRunning
				machine.Runtime.Phase = domain.RuntimeRunning
				machine.BootIntent.OriginalGeneration = machine.Runtime.Generation
				execution = backend.BootExecuting
			}
			store := physicalStore(t, machine)
			provider := &durableBootBackend{execution: execution}
			service := NewMachineService(store, nil, provider, nil)
			released := 0
			service.transitions.PCI = recordingPCI{release: func([]domain.PhysicalDeviceAttachment) error {
				saved, err := store.Resolve(t.Context(), machine.ID)
				if err != nil {
					return err
				}
				if saved.Runtime == nil {
					t.Fatal("runtime locator cleared before binding cleanup")
				}
				released++
				return nil
			}}
			machine, err := store.Resolve(t.Context(), machine.ID)
			if err != nil {
				t.Fatal(err)
			}
			if operation == "restart shutdown" {
				_, err = service.shutdownRestartRuntime(t.Context(), machine)
			} else {
				_, _, err = service.recoverRestartRuntime(t.Context(), machine)
			}
			if err != nil {
				t.Fatal(err)
			}
			saved, err := store.Resolve(t.Context(), machine.ID)
			if err != nil {
				t.Fatal(err)
			}
			if released != 1 || saved.Runtime != nil || saved.PhysicalDevices[0].RestoreUnbound {
				t.Fatalf("restart leaked physical binding: %+v", saved)
			}
		})
	}
}

func TestPhysicalFunctionBundlePartialBindRecovery(t *testing.T) {
	machine := physicalMachine()
	machine.PhysicalDevices[0].Name = "gpu/graphics"
	machine.PhysicalDevices = append(machine.PhysicalDevices, domain.PhysicalDeviceAttachment{Name: "gpu/audio", HostPCIAddress: "0000:41:00.1"})
	store := physicalStore(t, machine)
	bindFailure := errors.New("second function bind failed")
	host := recordingPCI{
		plan: func(d []domain.PhysicalDeviceAttachment) ([]domain.PhysicalDeviceAttachment, error) {
			d = append([]domain.PhysicalDeviceAttachment(nil), d...)
			for i := range d {
				d[i].RestoreUnbound = true
				d[i].DriverOverride = "original"
			}
			return d, nil
		},
		bind: func(d []domain.PhysicalDeviceAttachment) error {
			saved, err := store.Resolve(t.Context(), machine.ID)
			if err != nil {
				return err
			}
			for _, member := range saved.PhysicalDevices {
				if !member.RestoreUnbound {
					t.Fatal("bundle binding preceded durable restoration records")
				}
			}
			return bindFailure
		},
	}
	service := transitionService{Store: store, PCI: host}
	machine, err := store.Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := service.preparePhysicalDevices(t.Context(), machine); !errors.Is(err, bindFailure) {
		t.Fatalf("got %v", err)
	}
	restored := false
	recovery := newMachineRecovery(store, nil, identityObserver{})
	recovery.PCI = recordingPCI{release: func(d []domain.PhysicalDeviceAttachment) error {
		if len(d) != 2 || !d[0].RestoreUnbound || !d[1].RestoreUnbound {
			t.Fatalf("incomplete bundle recovery: %+v", d)
		}
		restored = true
		return nil
	}}
	if err := recovery.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	saved, err := store.Resolve(t.Context(), machine.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !restored || saved.Runtime != nil {
		t.Fatal("partial binding did not recover")
	}
	for _, member := range saved.PhysicalDevices {
		if member.RestoreUnbound {
			t.Fatal("restored bundle retained pending restore flag")
		}
	}
}
