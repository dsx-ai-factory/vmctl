// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package app

import (
	"io"
	"log"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/nvidia-dev/vmctl/internal/clients/firmwareregistry"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/firmwareartifact"
	"github.com/nvidia-dev/vmctl/internal/firmwareartifact/firmwaretest"
	"github.com/nvidia-dev/vmctl/internal/machinespec"
	vmstack "github.com/nvidia-dev/vmctl/internal/stack"
	"github.com/nvidia-dev/vmctl/internal/state"
)

func TestStackFirmwarePinsGuestVariantAndRequiresRecreation(t *testing.T) {
	server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	defer server.Close()
	ref, err := name.NewTag(strings.TrimPrefix(server.URL, "http://")+"/uefi:latest", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	client := firmwareregistry.Client{}
	amd, err := firmwaretest.Bundle("amd64")
	if err != nil {
		t.Fatal(err)
	}
	arm, err := firmwaretest.Bundle("arm64")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Push(t.Context(), ref, []firmwareartifact.Bundle{amd, arm}, false); err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	runtime, err := NewRuntimeFactory(RuntimeDependencies{HostArchitecture: "amd64"})(t.Context(), Scope{StateDir: directory})
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := runtime.Close(); err != nil {
			t.Error(err)
		}
	}()
	runtime.FirmwarePackages.Registry = client
	store := state.MustNew(directory)
	defer func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := store.AddImage(t.Context(), domain.Image{ID: "base-id", Tag: "base", Hash: "sha256:base", Current: true, Arch: "arm64", CPUs: 1, MemoryMiB: 512}); err != nil {
		t.Fatal(err)
	}
	config := vmstack.Config{Version: vmstack.FormatVersionV5, Name: "lab", VMs: map[string]vmstack.VMConfig{"host": {Image: "base", Arch: "arm64", FirmwareImage: &vmstack.FirmwareImageConfig{Image: ref.Name()}}}}
	plan, err := runtime.Stacks.PrepareUp(t.Context(), StackUpRequest{Config: config})
	if err != nil {
		t.Fatal(err)
	}
	spec := plan.request.Machines["host"].Spec
	if spec.Arch != "aarch64" || spec.FirmwareDigest == "" || spec.FirmwareImage != ref.Name() || spec.Firmware == "" {
		t.Fatalf("spec=%+v", spec)
	}
	saved := machineFromResolvedSpec(spec, time.Now())
	saved.State = domain.MachineStopped
	if err := store.Add(t.Context(), saved); err != nil {
		t.Fatal(err)
	}
	arm.Metadata.Version = "2.0.0"
	if _, err := client.Push(t.Context(), ref, []firmwareartifact.Bundle{arm}, true); err != nil {
		t.Fatal(err)
	}
	if _, err := runtime.FirmwarePackages.ForArchitecture("arm64").Pull(t.Context(), ref); err != nil {
		t.Fatal(err)
	}
	plan, err = runtime.Stacks.PrepareUp(t.Context(), StackUpRequest{Config: config})
	if err != nil {
		t.Fatal(err)
	}
	if got := plan.request.Machines["host"].Spec.FirmwareDigest; got != saved.FirmwareDigest {
		t.Fatalf("moved tag changed pin: %s", got)
	}
	alias := ref.Context().Tag("2.0.0")
	if _, err := client.Push(t.Context(), alias, []firmwareartifact.Bundle{arm}, false); err != nil {
		t.Fatal(err)
	}
	vm := config.VMs["host"]
	vm.FirmwareImage = &vmstack.FirmwareImageConfig{Image: alias.Name()}
	config.VMs["host"] = vm
	plan, err = runtime.Stacks.PrepareUp(t.Context(), StackUpRequest{Config: config})
	if err != nil {
		t.Fatal(err)
	}
	if field, diff := machinespec.FirstMachineDifference(plan.request.Machines["host"].Spec, saved); !diff || field != machinespec.FieldFirmware {
		t.Fatalf("difference=%s,%v", field, diff)
	}
	loaded, err := store.Resolve(t.Context(), saved.ID)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.FirmwareDigest != saved.FirmwareDigest || loaded.FirmwareImage != saved.FirmwareImage {
		t.Fatal("firmware pin did not survive persistence")
	}
	if err := runtime.FirmwarePackages.CheckMachine(t.Context(), loaded); err != nil {
		t.Fatal(err)
	}
}
