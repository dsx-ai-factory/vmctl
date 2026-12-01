// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/lifecycle"
	"github.com/NVIDIA/vmctl/internal/physicalpci"
	vmstack "github.com/NVIDIA/vmctl/internal/stack"
	"github.com/NVIDIA/vmctl/internal/state"
)

func TestPhysicalStackPlanningAndRegistration(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	host := physicalpci.Host{Sysfs: filepath.Join(t.TempDir(), "sys")}
	image := domain.Image{ID: "base-id", Tag: "base", Hash: "sha256:base", Current: true, Arch: "amd64", CPUs: 1, MemoryMiB: 512}
	if err := store.AddImage(t.Context(), image); err != nil {
		t.Fatal(err)
	}
	image, err := store.ResolveImage(t.Context(), image.Tag)
	if err != nil {
		t.Fatal(err)
	}
	config := vmstack.Config{Version: "0.5", Name: "lab", Devices: map[string]vmstack.DeviceConfig{}, VMs: map[string]vmstack.VMConfig{}}
	for i, address := range []string{"0000:41:00.0", "0000:61:00.0"} {
		key := []string{"a", "b"}[i]
		device := filepath.Join(host.Sysfs, "bus/pci/devices", address)
		group := filepath.Join(host.Sysfs, "kernel/iommu_groups", key)
		if err := os.MkdirAll(device, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.MkdirAll(filepath.Join(group, "devices"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(group, "devices", address), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(device, "driver_override"), []byte("(null)\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(group, filepath.Join(device, "iommu_group")); err != nil {
			t.Fatal(err)
		}
		config.Devices[key] = vmstack.DeviceConfig{Type: "passthrough", HostPCIAddress: address}
		config.VMs[key] = vmstack.VMConfig{Image: "base", Accelerator: "kvm", Devices: map[string]vmstack.VMDeviceConfig{"gpu": {Source: key, PCIAddress: "0000:01:00.0"}}}
	}
	resources := vmstack.NewStackService(store, nil)
	application := stackApplication{config: StackServiceConfig{PhysicalPCI: host, HostArchitecture: "amd64", ResolveUpResolved: resources.ResolveUp, ResolveImage: store.ResolveImage, ResolveNetwork: func(context.Context, string) (domain.Network, error) {
		t.Fatal("unexpected network lookup")
		return domain.Network{}, nil
	}}}
	plan, err := application.prepareUp(t.Context(), StackUpRequest{Config: config})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.request.DeviceUpdates) != 0 {
		t.Fatal("physical devices staged emulator updates")
	}
	for _, name := range []string{"a", "b"} {
		resolved := plan.request.Machines[name]
		if len(resolved.Devices) != 0 || len(resolved.PhysicalDevices) != 1 || resolved.PhysicalDevices[0].Source != "lab/"+name || resolved.PhysicalDevices[0].RestoreUnbound {
			t.Fatalf("invalid plan: %+v", resolved)
		}
		runtime := NewStackRuntime(StackRuntimeConfig{Store: store, CreateMachine: func(ctx context.Context, request lifecycle.CreationRequest) (domain.Machine, error) {
			m := request.Machine
			if err := store.Add(ctx, m); err != nil {
				return domain.Machine{}, err
			}
			return m, nil
		}})
		created, err := runtime.CreateMachine(t.Context(), resolved)
		if err != nil {
			t.Fatal(err)
		}
		if len(created.PhysicalDevices) != 1 || created.PhysicalDevices[0].HostPCIAddress != config.Devices[name].HostPCIAddress {
			t.Fatal("physical reservation lost during machine creation")
		}
	}
}

func TestPhysicalStackBuildNeedsNoEmulationService(t *testing.T) {
	application := stackApplication{}
	config := vmstack.Config{Version: "0.5", Name: "lab", Devices: map[string]vmstack.DeviceConfig{"gpu": {Type: "passthrough", HostPCIAddress: "0000:41:00.0"}}, VMs: map[string]vmstack.VMConfig{"node": {Image: "base", Devices: map[string]vmstack.VMDeviceConfig{"gpu": {Source: "gpu"}}}}}
	devices, err := application.prepareDevices(t.Context(), config)
	if err != nil || len(devices) != 0 {
		t.Fatalf("physical declaration entered emulation package path: %v %v", devices, err)
	}
}

func TestPhysicalFunctionBundlePlanningAndRegistration(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	host := physicalpci.Host{Sysfs: filepath.Join(t.TempDir(), "sys")}
	image := domain.Image{ID: "base-id", Tag: "base", Hash: "sha256:base", Current: true, Arch: "amd64", CPUs: 1, MemoryMiB: 512}
	if err := store.AddImage(t.Context(), image); err != nil {
		t.Fatal(err)
	}
	group := filepath.Join(host.Sysfs, "kernel/iommu_groups/1")
	for _, address := range []string{"0000:41:00.0", "0000:41:00.1"} {
		device := filepath.Join(host.Sysfs, "bus/pci/devices", address)
		for _, dir := range []string{device, filepath.Join(group, "devices")} {
			if err := os.MkdirAll(dir, 0700); err != nil {
				t.Fatal(err)
			}
		}
		if err := os.WriteFile(filepath.Join(group, "devices", address), nil, 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(device, "driver_override"), []byte("(null)\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(group, filepath.Join(device, "iommu_group")); err != nil {
			t.Fatal(err)
		}
	}
	config := vmstack.Config{Version: "0.7", Name: "lab", Devices: map[string]vmstack.DeviceConfig{"gpu": {Type: "passthrough", Functions: map[string]vmstack.PhysicalFunctionConfig{"graphics": {HostPCIAddress: "0000:41:00.0"}, "audio": {HostPCIAddress: "0000:41:00.1"}}}}, VMs: map[string]vmstack.VMConfig{"node": {Image: "base", Accelerator: "kvm", Devices: map[string]vmstack.VMDeviceConfig{"gpu": {Source: "gpu"}}}}}
	resources := vmstack.NewStackService(store, nil)
	application := stackApplication{config: StackServiceConfig{PhysicalPCI: host, HostArchitecture: "amd64", ResolveUpResolved: resources.ResolveUp, ResolveImage: store.ResolveImage}}
	plan, err := application.prepareUp(t.Context(), StackUpRequest{Config: config})
	if err != nil {
		t.Fatal(err)
	}
	resolved := plan.request.Machines["node"]
	if len(resolved.PhysicalDevices) != 2 || resolved.PhysicalDevices[0].Name != "gpu/graphics" || resolved.PhysicalDevices[1].Name != "gpu/audio" {
		t.Fatalf("incorrect bundle expansion: %+v", resolved.PhysicalDevices)
	}
	runtime := NewStackRuntime(StackRuntimeConfig{Store: store, CreateMachine: func(ctx context.Context, request lifecycle.CreationRequest) (domain.Machine, error) {
		if err := store.Add(ctx, request.Machine); err != nil {
			return domain.Machine{}, err
		}
		return request.Machine, nil
	}})
	created, err := runtime.CreateMachine(t.Context(), resolved)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := store.Resolve(t.Context(), created.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(saved.PhysicalDevices) != 2 || saved.PhysicalDevices[0].PCIGroup() != "physical:gpu" || saved.PhysicalDevices[1].PCIGroup() != "physical:gpu" {
		t.Fatalf("lost bundle identity: %+v", saved.PhysicalDevices)
	}
}
