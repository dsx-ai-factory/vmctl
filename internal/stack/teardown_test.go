// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package stack

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/device"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/internal/state"
)

type deviceTeardownFixture struct {
	store   *state.Store
	devices device.Service
	stacks  StackService
	source  string
	device  domain.VirtualDevice
}

func newDeviceTeardownFixture(t *testing.T) *deviceTeardownFixture {
	t.Helper()
	f := &deviceTeardownFixture{store: state.MustNew(t.TempDir()), source: t.TempDir()}
	t.Cleanup(func() {
		if err := f.store.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := os.WriteFile(filepath.Join(f.source, "device.json"), []byte(`{"abi":2,"name":"simple","ports":{"left":{"pci":{"vendor_id":4660,"device_id":4592,"class_id":2176,"revision":255},"bars":[4096]},"right":{"pci":{"vendor_id":4660,"device_id":4592,"class_id":2176,"revision":255},"bars":[4096]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	f.compose()
	d, err := f.devices.Ensure(t.Context(), "lab", "device", f.source, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	f.device = d
	if err := f.store.UpsertStackRegistration(t.Context(), domain.StackRegistration{Name: "lab", Source: "/missing/stack.yaml"}); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f *deviceTeardownFixture) compose() {
	f.devices = device.Service{Store: f.store, Build: func(_ context.Context, _ string, output string) error {
		return os.WriteFile(output, []byte("library"), 0600)
	}}
	f.stacks = NewStackService(f.store, &recordingRuntime{})
	f.stacks.RemoveDevice = f.devices.Remove
}

func (f *deviceTeardownFixture) reopen(t *testing.T) {
	t.Helper()
	dir := f.store.Dir()
	if err := f.store.Close(); err != nil {
		t.Fatal(err)
	}
	f.store = state.MustNew(dir)
	f.compose()
}

func TestDeviceTeardownRetainsStackAndResumesWithoutManifest(t *testing.T) {
	f := newDeviceTeardownFixture(t)
	directory := filepath.Dir(f.device.Library)
	if err := os.Chmod(directory, 0500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(directory, 0700); err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Error(err)
		}
	})
	if _, err := f.stacks.DownRegistered(t.Context(), "lab", DownOptions{Force: true}); err == nil {
		t.Fatal("expected cleanup failure")
	}
	d, err := f.devices.Resolve(t.Context(), f.device.ID)
	if err != nil || d.Phase != "deleting" {
		t.Fatalf("pending device=%+v, %v", d, err)
	}
	deployment, err := f.stacks.InspectDeployment(t.Context(), "lab")
	if err != nil || !deployment.Registered || deployment.Teardown == nil {
		t.Fatalf("lost stack cleanup intent: %+v, %v", deployment, err)
	}
	if _, err := f.devices.Ensure(t.Context(), "lab", "another", f.source, 0, false); err == nil {
		t.Fatal("built a new child during teardown")
	}
	if err := os.RemoveAll(f.source); err != nil {
		t.Fatal(err)
	}
	f.reopen(t)
	if err := os.Chmod(directory, 0700); err != nil {
		t.Fatal(err)
	}
	if err := f.stacks.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("artifacts remain: %v", err)
	}
	if _, err := f.store.StackRegistration(t.Context(), "lab"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("registration remains: %v", err)
	}
	if _, err := f.store.StackTeardown(t.Context(), "lab"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("intent remains: %v", err)
	}
}

func TestBuildOnlyDeviceCanBeTornDownByName(t *testing.T) {
	f := newDeviceTeardownFixture(t)
	if err := f.store.RemoveStackRegistration(t.Context(), "lab"); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(f.source); err != nil {
		t.Fatal(err)
	}
	if _, err := f.stacks.DownRegistered(t.Context(), "lab", DownOptions{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.device.Library); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("artifacts remain: %v", err)
	}
}

func TestStackCannotFinishWhenCleanupProviderLeavesDevice(t *testing.T) {
	f := newDeviceTeardownFixture(t)
	f.stacks.RemoveDevice = func(context.Context, string) error { return nil }
	_, err := f.stacks.DownRegistered(t.Context(), "lab", DownOptions{})
	if err == nil {
		t.Fatal("stack finished while a device remained")
	}
	if _, err := f.store.StackRegistration(t.Context(), "lab"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.StackTeardown(t.Context(), "lab"); err != nil {
		t.Fatal(err)
	}
	f.stacks.RemoveDevice = f.devices.Remove
	if err := f.stacks.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestStaleTeardownWorkerDoesNotDeleteNewStack(t *testing.T) {
	f := newDeviceTeardownFixture(t)
	if _, err := f.stacks.DownRegistered(t.Context(), "lab", DownOptions{}); err != nil {
		t.Fatal(err)
	}
	replacement, err := f.devices.Ensure(t.Context(), "lab", "device", f.source, 0, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.stacks.reconcileTeardown(t.Context(), "lab"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.devices.Resolve(t.Context(), replacement.ID); err != nil {
		t.Fatal(err)
	}
}

type interruptedNetworkRuntime struct {
	recordingRuntime
	fail    bool
	cleaned domain.Network
	cleanup func(context.Context) error
}

func (r *interruptedNetworkRuntime) DestroyNetwork(ctx context.Context, n domain.Network, _ DownOptions) error {
	if _, err := r.store.RemoveNetwork(ctx, n.ID); err != nil {
		return err
	}
	if r.fail {
		return errors.New("interrupted before namespace cleanup")
	}
	if r.cleanup != nil {
		if err := r.cleanup(ctx); err != nil {
			return err
		}
	}
	r.cleaned = n
	return nil
}

func TestStackRecoversNetworkAfterCatalogRemoval(t *testing.T) {
	f := newDeviceTeardownFixture(t)
	n := domain.Network{ID: "network", Name: "network", Stack: "lab", Bridge: "bridge", NamespacePID: 123,
		NamespaceProcessStartTime: 456, NamespaceHostBootID: "boot"}
	if err := f.store.AddNetwork(t.Context(), n); err != nil {
		t.Fatal(err)
	}
	runtime := &interruptedNetworkRuntime{recordingRuntime: recordingRuntime{store: f.store}, fail: true}
	f.stacks.Runtime = runtime
	if _, err := f.stacks.DownRegistered(t.Context(), "lab", DownOptions{}); err == nil {
		t.Fatal("expected interrupted namespace cleanup")
	}
	if _, err := f.store.ResolveNetwork(t.Context(), n.ID); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("catalog removal did not happen: %v", err)
	}
	if err := f.store.FinishStackTeardown(t.Context(), "lab"); err == nil {
		t.Fatal("forgot a network whose runtime cleanup was not acknowledged")
	}
	f.reopen(t)
	runtime = &interruptedNetworkRuntime{recordingRuntime: recordingRuntime{store: f.store}}
	f.stacks.Runtime = runtime
	if err := f.stacks.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if runtime.cleaned != n {
		t.Fatalf("recovery lost the network runtime identity: %+v", runtime.cleaned)
	}
	if _, err := f.store.StackRegistration(t.Context(), "lab"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("registration remains: %v", err)
	}
}

func TestStackRetainsBoundDeviceWhenMachineCleanupDoesNotComplete(t *testing.T) {
	f := newDeviceTeardownFixture(t)
	m := domain.Machine{ID: "machine", Name: "machine", Stack: "lab", State: domain.MachineRunning,
		Devices: []domain.DeviceAttachment{{Name: "device", DeviceID: f.device.ID, Source: f.device.Name,
			Port: "left", Library: f.device.Library}}}
	if err := f.store.Add(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	// This provider acknowledges stop and destruction without applying either.
	// The state boundary must still refuse to forget the stack or its device.
	if _, err := f.stacks.DownRegistered(t.Context(), "lab", DownOptions{}); err == nil {
		t.Fatal("finished with a live device owner")
	}
	if _, err := f.store.StackRegistration(t.Context(), "lab"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.StackTeardown(t.Context(), "lab"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.device.Library); err != nil {
		t.Fatal(err)
	}
}
