// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package devicecontroller

import (
	"context"
	"fmt"
	"github.com/nvidia-dev/vmctl/internal/clients/godevice"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
	"github.com/nvidia-dev/vmctl/pkg/device"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func workerStore(t *testing.T) (*state.Store, domain.VirtualDevice) {
	t.Helper()
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	executable := filepath.Join(t.TempDir(), "worker")
	source, err := filepath.Abs("testdata/worker")
	if err != nil {
		t.Fatal(err)
	}
	if err := godevice.Build(t.Context(), source, executable); err != nil {
		t.Fatal(err)
	}
	d := domain.VirtualDevice{ID: "power", Name: "board/power", Stack: "board", Library: executable, Descriptor: domain.DeviceDescriptor{ABI: 2, Name: "fixture", Controller: true, Ports: map[string]device.PCIInterface{"host": {}, "chip": {}}}, Ports: []domain.DevicePort{{Name: "host", BindingID: "host-binding"}, {Name: "chip", BindingID: "chip-binding"}}}
	if err := store.AddDevice(t.Context(), d); err != nil {
		t.Fatal(err)
	}
	for _, p := range d.Ports {
		grant := "observe"
		if p.Name == "chip" {
			grant = "ensure_on"
		}
		m := domain.Machine{ID: p.Name, Name: p.Name, Stack: d.Stack, State: domain.MachineStopped, Devices: []domain.DeviceAttachment{{Name: "board_power", DeviceID: d.ID, Source: d.Name, Port: p.Name, Library: executable, Lifecycle: []string{grant}}}}
		if err := store.Add(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	if err := store.SetStackControllers(t.Context(), d.Stack, true); err != nil {
		t.Fatal(err)
	}
	devices, err := store.ListDevices(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return store, devices[0]
}

func TestWorkerProcessScopedPowerReplayAndRevocation(t *testing.T) {
	store, d := workerStore(t)
	var starts atomic.Int32
	service := &Service{Open: func(string, vmdconfig.VMDConfig) (*state.Store, func() error, error) {
		return store, func() error { return nil }, nil
	}, Ensure: func(ctx context.Context, _ *state.Store, target string, authorize func(context.Context) error, _ vmdconfig.VMDConfig) error {
		if target != "chip" {
			t.Errorf("wrong target=%s", target)
		}
		if err := authorize(ctx); err != nil {
			return err
		}
		// Leave the catalog stopped, modeling a deliberate shutdown after success.
		// A replay must still return success without reaching this callback again.
		starts.Add(1)
		return nil
	}}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- service.runWorker(ctx, store.Dir(), vmdconfig.Default(), d) }()
	deadline := time.NewTimer(20 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	for {
		event, err := store.DeviceLifecycle(t.Context(), "host", 0)
		if err == nil && event.Power == device.MachinePowerOff {
			break
		}
		select {
		case err := <-done:
			t.Fatalf("worker stopped early: %v", err)
		case <-deadline.C:
			t.Fatal("worker did not reach observation")
		case <-ticker.C:
		}
	}
	if starts.Load() != 1 {
		t.Fatalf("starts=%d", starts.Load())
	}
	if err := store.SetStackControllers(t.Context(), d.Stack, false); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err == nil || !strings.Contains(err.Error(), "controller attachment authority is unavailable") {
			t.Fatalf("revocation result=%v", err)
		}
	case <-deadline.C:
		t.Fatal("revocation did not terminate worker")
	}
	if starts.Load() != 1 {
		t.Fatal("revocation caused another power operation")
	}
}

func TestEnsureOnRejectsRevokedAuthorityAtMutation(t *testing.T) {
	store, d := workerStore(t)
	p := d.Ports[0]
	for _, port := range d.Ports {
		if port.Name == "chip" {
			p = port
		}
	}
	if err := store.AcceptDevicePower(t.Context(), d.ID, p.BindingID, "queued"); err != nil {
		t.Fatal(err)
	}
	if err := store.SetStackControllers(t.Context(), d.Stack, false); err != nil {
		t.Fatal(err)
	}
	service := &Service{Ensure: func(ctx context.Context, _ *state.Store, _ string, authorize func(context.Context) error, _ vmdconfig.VMDConfig) error {
		return authorize(ctx)
	}}
	err := service.ensureOn(t.Context(), store, vmdconfig.Default(), d, p, "queued")
	if err == nil || !strings.Contains(err.Error(), "controller attachment authority is unavailable") {
		t.Fatalf("mutation error=%v", err)
	}
	if _, err := store.DevicePowerResult(t.Context(), d.ID, p.BindingID, "queued"); err == nil {
		t.Fatal("revoked request was not completed with failure")
	}
}

func TestWorkerRetainsPowerFailureAfterSocketCloses(t *testing.T) {
	store, d := workerStore(t)
	service := &Service{Open: func(string, vmdconfig.VMDConfig) (*state.Store, func() error, error) {
		return store, func() error { return nil }, nil
	}, Ensure: func(context.Context, *state.Store, string, func(context.Context) error, vmdconfig.VMDConfig) error {
		return fmt.Errorf("chip start failed")
	}}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	err := service.runWorker(ctx, store.Dir(), vmdconfig.Default(), d)
	if err == nil || !strings.Contains(err.Error(), "chip start failed") {
		t.Fatalf("power failure hidden: %v", err)
	}
}
