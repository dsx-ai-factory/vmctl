// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"encoding/json"
	"io"
	"log"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/go-containerregistry/pkg/name"
	"github.com/google/go-containerregistry/pkg/registry"
	"github.com/nvidia-dev/vmctl/internal/clients/deviceregistry"
	"github.com/nvidia-dev/vmctl/internal/deviceartifact"
	"github.com/nvidia-dev/vmctl/internal/deviceartifact/devicetest"
	"github.com/nvidia-dev/vmctl/internal/domain"
	vmstack "github.com/nvidia-dev/vmctl/internal/stack"
)

func TestThreePortStackBuildAndImageBindings(t *testing.T) {
	b, err := devicetest.Bundle("amd64")
	if err != nil {
		t.Fatal(err)
	}
	b.Metadata.Device.Ports = devicetest.Ports("host", "dpu", "server")
	b.Config, err = deviceartifact.Encode(b.Metadata)
	if err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(registry.New(registry.Logger(log.New(io.Discard, "", 0))))
	defer server.Close()
	ref, err := name.NewTag(server.Listener.Addr().String()+"/simple:1.0.0", name.Insecure)
	if err != nil {
		t.Fatal(err)
	}
	client := deviceregistry.Client{}
	if _, err := client.Push(t.Context(), ref, []deviceartifact.Bundle{b}, false); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"build", "image"} {
		t.Run(kind, func(t *testing.T) {
			runtime, err := NewRuntimeFactory(RuntimeDependencies{HostArchitecture: "amd64"})(t.Context(), Scope{StateDir: t.TempDir()})
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if err := runtime.Close(); err != nil {
					t.Error(err)
				}
			})
			runtime.DevicePackages.Registry, runtime.DevicePackages.Platform = client, b.Metadata.Platform
			runtime.Devices.Build = func(_ context.Context, _ string, output string) error {
				if kind != "build" {
					t.Fatal("image declaration compiled source")
				}
				return os.WriteFile(output, []byte("test library"), 0600)
			}
			if err := runtime.Devices.Store.AddImage(t.Context(), domain.Image{ID: "base-id", Tag: "base", Hash: "sha256:base", Current: true, Arch: "amd64", CPUs: 1, MemoryMiB: 512}); err != nil {
				t.Fatal(err)
			}
			declaration := vmstack.DeviceConfig{Image: ref.Name()}
			if kind == "build" {
				source := t.TempDir()
				data, err := json.Marshal(b.Metadata.Device)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(source, "device.json"), data, 0600); err != nil {
					t.Fatal(err)
				}
				declaration = vmstack.DeviceConfig{Build: source}
			}
			config := vmstack.Config{Version: vmstack.FormatVersionV5, Name: "lab", Devices: map[string]vmstack.DeviceConfig{"link": declaration}, VMs: map[string]vmstack.VMConfig{
				"host": {Image: "base", Devices: map[string]vmstack.VMDeviceConfig{"client": {Source: "link", Port: "host"}}},
				"dpu":  {Image: "base", Devices: map[string]vmstack.VMDeviceConfig{"client": {Source: "link", Port: "dpu"}, "server": {Source: "link", Port: "server"}}},
			}}
			if err := config.Validate(); err != nil {
				t.Fatal(err)
			}
			if _, err := runtime.Stacks.Build(t.Context(), StackBuildRequest{Config: config}); err != nil {
				t.Fatal(err)
			}
			plan, err := runtime.Stacks.PrepareUp(t.Context(), StackUpRequest{Config: config})
			if err != nil {
				t.Fatal(err)
			}
			host, dpu := plan.request.Machines["host"].Devices, plan.request.Machines["dpu"].Devices
			if len(host) != 1 || len(dpu) != 2 || host[0].Port != "host" || dpu[0].Port != "dpu" || dpu[1].Port != "server" {
				t.Fatal("host/DPU membership or binding order changed")
			}
			for _, a := range append(host, dpu...) {
				if len(a.Peers) != 2 || a.DeviceID != host[0].DeviceID || a.Library != host[0].Library {
					t.Fatal("attachments do not share the logical device and its membership")
				}
				for _, peer := range a.Peers {
					if peer.Transport.BindingID != a.Policy.BindingID || peer.Port == a.Port {
						t.Fatal("attachment received another port's launch identity")
					}
				}
			}
		})
	}
}
