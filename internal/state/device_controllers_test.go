// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"errors"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"testing"
)

func controllerStore(t *testing.T) (*Store, domain.VirtualDevice) {
	t.Helper()
	s := MustNew(t.TempDir())
	t.Cleanup(func() { closeTestResource(t, s) })
	d := domain.VirtualDevice{ID: "controller", Name: "board/power", Stack: "board", Library: "/controller", Descriptor: domain.DeviceDescriptor{ABI: 2, Name: "power", Controller: true, Ports: map[string]device.PCIInterface{"host": {}, "chip": {}}}, Ports: []domain.DevicePort{{Name: "host", BindingID: "host-binding"}, {Name: "chip", BindingID: "chip-binding"}}}
	if err := s.AddDevice(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	for _, p := range d.Ports {
		grant := "observe"
		if p.Name == "chip" {
			grant = "ensure_on"
		}
		m := domain.Machine{ID: p.Name, Name: p.Name, Stack: d.Stack, State: domain.MachineStopped, Devices: []domain.DeviceAttachment{{Name: "power", DeviceID: d.ID, Source: d.Name, Port: p.Name, Library: d.Library, Lifecycle: []string{grant}}}}
		if err := s.Add(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.SetStackControllers(t.Context(), d.Stack, true); err != nil {
		t.Fatal(err)
	}
	devices, err := s.ListDevices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return s, devices[0]
}

func TestControllerGrantsPersistAndRevoke(t *testing.T) {
	s, d := controllerStore(t)
	p, err := s.ControllerPort(t.Context(), d.ID, d.ControllerEpoch, "chip", "ensure_on")
	if err != nil {
		t.Fatal(err)
	}
	if p.MachineID != "chip" || p.BindingID != "chip-binding" {
		t.Fatalf("port=%+v", p)
	}
	_, err = s.ControllerPort(t.Context(), d.ID, d.ControllerEpoch, "host", "ensure_on")
	want := "controller attachment authority is unavailable\n  device ID: controller\n  port: host\n  capability: ensure_on"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v", err)
	}
	if err := s.SetStackControllers(t.Context(), d.Stack, false); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ControllerPort(t.Context(), d.ID, d.ControllerEpoch, "chip", "ensure_on"); err == nil {
		t.Fatal("revoked worker retained authority")
	}
	if err := s.SetStackControllers(t.Context(), d.Stack, true); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ControllerPort(t.Context(), d.ID, d.ControllerEpoch, "chip", "ensure_on"); err == nil {
		t.Fatal("old epoch regained authority")
	}
}

func TestControllerLifecycleOrderingAndStoppedRace(t *testing.T) {
	s, _ := controllerStore(t)
	if err := s.RecordDeviceStopped(t.Context(), "host", 0); err != nil {
		t.Fatal(err)
	}
	first, err := s.DeviceLifecycle(t.Context(), "host", 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordDeviceLifecycle(t.Context(), "host", "generation", "reset", device.LifecycleReset, device.MachinePowerOn); err != nil {
		t.Fatal(err)
	}
	reset, err := s.DeviceLifecycle(t.Context(), "host", first.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.RecordDeviceStopped(t.Context(), "host", first.Revision); err != nil {
		t.Fatal(err)
	}
	if err := s.RecordDeviceLifecycle(t.Context(), "host", "generation", "reset", device.LifecycleReset, device.MachinePowerOn); err != nil {
		t.Fatal(err)
	}
	if _, err := s.DeviceLifecycle(t.Context(), "host", reset.Revision); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("stale snapshot or duplicate reset appended: %v", err)
	}
	if err := s.RecordDeviceStopped(t.Context(), "host", reset.Revision); err != nil {
		t.Fatal(err)
	}
	off, err := s.DeviceLifecycle(t.Context(), "host", reset.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if off.Power != device.MachinePowerOff || off.Revision <= reset.Revision {
		t.Fatalf("off=%+v", off)
	}
}

func TestControllerPowerReplayAndInterruptedRecovery(t *testing.T) {
	s, d := controllerStore(t)
	for _, id := range []string{"completed", "interrupted"} {
		if err := s.AcceptDevicePower(t.Context(), d.ID, "chip-binding", id); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.FinishDevicePower(t.Context(), d.ID, "chip-binding", "completed", nil); err != nil {
		t.Fatal(err)
	}
	if err := s.AcceptDevicePower(t.Context(), d.ID, "chip-binding", "completed"); err != nil {
		t.Fatal(err)
	}
	if err := s.FailInterruptedDevicePower(t.Context(), d.ID); err != nil {
		t.Fatal(err)
	}
	complete, err := s.DevicePowerResult(t.Context(), d.ID, "chip-binding", "completed")
	if err != nil || !complete {
		t.Fatalf("replay=%v %v", complete, err)
	}
	if _, err := s.DevicePowerResult(t.Context(), d.ID, "chip-binding", "interrupted"); err == nil {
		t.Fatal("interrupted request has no terminal failure")
	}
}

func TestControllerRecoverySnapshotDoesNotInventStartup(t *testing.T) {
	s, _ := controllerStore(t)
	if err := s.RecordDeviceLifecycleSnapshot(t.Context(), "host", "same-runtime", device.MachinePowerOn); err != nil {
		t.Fatal(err)
	}
	first, err := s.DeviceLifecycle(t.Context(), "host", 0)
	if err != nil {
		t.Fatal(err)
	}
	if first.Kind != device.LifecycleStarted {
		t.Fatalf("initial=%+v", first)
	}
	if err := s.RecordDeviceLifecycleSnapshot(t.Context(), "host", "same-runtime", device.MachinePowerPaused); err != nil {
		t.Fatal(err)
	}
	recovery, err := s.DeviceLifecycle(t.Context(), "host", first.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if recovery.Kind != device.LifecycleSnapshot || recovery.Power != device.MachinePowerPaused {
		t.Fatalf("recovery=%+v", recovery)
	}
	if err := s.RecordDeviceLifecycleSnapshot(t.Context(), "host", "new-runtime", device.MachinePowerOn); err != nil {
		t.Fatal(err)
	}
	next, err := s.DeviceLifecycle(t.Context(), "host", recovery.Revision)
	if err != nil {
		t.Fatal(err)
	}
	if next.Kind != device.LifecycleStarted {
		t.Fatalf("next=%+v", next)
	}
}

func TestControllerCannotBePairedAcrossCatalogs(t *testing.T) {
	s, d := controllerStore(t)
	p := d.Ports[0]
	err := s.SetDevicePeer(t.Context(), d.ID, p.Name, "", "offer", p.Policy, p.Policy)
	if err == nil || err.Error() != "logical controllers require local attachments" {
		t.Fatalf("pairing error=%v", err)
	}
}
