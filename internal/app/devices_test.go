// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
	vmstack "github.com/nvidia-dev/vmctl/internal/stack"
	"github.com/nvidia-dev/vmctl/internal/state"
)

func TestNativeBindingAcceptsDefaultQ35MachineType(t *testing.T) {
	directory := t.TempDir()
	runtime, err := NewRuntimeFactory(RuntimeDependencies{HostArchitecture: "amd64"})(t.Context(), Scope{StateDir: directory})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := runtime.Close(); err != nil {
			t.Error(err)
		}
	})
	runtime.Devices.Build = func(_ context.Context, _ string, output string) error {
		return os.WriteFile(output, []byte("test library"), 0600)
	}
	store := state.MustNew(directory)
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := store.AddImage(t.Context(), domain.Image{ID: "base-id", Tag: "base", Hash: "sha256:base", Current: true, Arch: "amd64", CPUs: 1, MemoryMiB: 512}); err != nil {
		t.Fatal(err)
	}
	source := t.TempDir()
	if err := os.WriteFile(filepath.Join(source, "device.json"), []byte(`{"abi":1,"name":"simple","ports":["left","right"],"vendor_id":4660,"device_id":4592,"bar_size":4096}`), 0600); err != nil {
		t.Fatal(err)
	}
	config := vmstack.Config{Version: vmstack.FormatVersionV5, Name: "lab", Devices: map[string]vmstack.DeviceConfig{"simple0": {Build: source}}, VMs: map[string]vmstack.VMConfig{"host0": {Image: "base", Devices: map[string]vmstack.VMDeviceConfig{"simple": {Source: "simple0", Port: "left"}}}}}
	plan, err := runtime.Stacks.PrepareUp(t.Context(), StackUpRequest{Config: config})
	if err != nil {
		t.Fatal(err)
	}
	resolved := plan.request.Machines["host0"]
	if resolved.Spec.MachineType != "" {
		t.Fatal("fixture must exercise the runtime's default q35 selection")
	}
	if len(resolved.Devices) != 1 || resolved.Devices[0].Port != "left" || resolved.Devices[0].Source != "lab/simple0" || resolved.Devices[0].Policy.BindingID == "" {
		t.Fatal("native binding was not resolved")
	}
}
