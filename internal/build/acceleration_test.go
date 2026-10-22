// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package build

import (
	"errors"
	"reflect"
	"syscall"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/architecture"
	toolpacker "github.com/nvidia-dev/vmctl/internal/clients/packer"
	packerdry "github.com/nvidia-dev/vmctl/internal/clients/packer/dryrun"
	"github.com/nvidia-dev/vmctl/internal/clients/qemuimg"
	qemuimgdry "github.com/nvidia-dev/vmctl/internal/clients/qemuimg/dryrun"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

func TestPackerBuildDetectsAcceleration(t *testing.T) {
	for _, test := range []struct {
		name, host, guest, accelerator, cpu string
		probeErr                            error
		probeCalls                          int
	}{
		{"native x86 KVM", "amd64", "x86_64", "kvm", "host", nil, 1},
		{"native ARM KVM", "arm64", "aarch64", "kvm", "host", nil, 1},
		{"missing KVM", "amd64", "amd64", "tcg", "qemu64", syscall.ENOENT, 1},
		{"inaccessible KVM", "arm64", "arm64", "tcg", "cortex-a72", syscall.EACCES, 1},
		{"ARM on x86", "amd64", "aarch64", "tcg", "cortex-a72", nil, 0},
		{"x86 on ARM", "arm64", "x86_64", "tcg", "qemu64", nil, 0},
		{"default recipe architecture", "amd64", "", "kvm", "host", nil, 1},
		{"default recipe on ARM", "arm64", "", "tcg", "qemu64", nil, 0},
		{"host selector", "arm64", "host", "kvm", "host", nil, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			artifact := toolpacker.Artifact{DiskPath: "/output/disk.qcow2"}
			client := packerdry.New(artifact)
			disks := qemuimgdry.New()
			disks.SetInfo(artifact.DiskPath, qemuimg.Info{Format: "qcow2", VirtualSizeBytes: 8 << 30})
			builder := NewPackerWithClients(client, disks)
			builder.HostArchitecture = test.host
			calls := 0
			builder.KVMProbe = func() error { calls++; return test.probeErr }
			var warnings []error
			builder.Warn = func(err error) { warnings = append(warnings, err) }
			variables := map[string]string{"release": "stable"}
			image, err := builder.Build(t.Context(), buildDirectory(t), variables, nil, domain.ImageRecipe{Format: "qcow2", Arch: test.guest})
			if err != nil {
				t.Fatal(err)
			}
			got := client.Actions()[0].Request.Variables
			if got["vm_accelerator"] != test.accelerator || got["vm_cpu_model"] != test.cpu || got["release"] != "stable" {
				t.Fatalf("build variables = %#v", got)
			}
			if calls != test.probeCalls {
				t.Fatalf("probe calls = %d, want %d", calls, test.probeCalls)
			}
			if test.probeErr != nil {
				if len(warnings) != 1 || !errors.Is(warnings[0], test.probeErr) {
					t.Fatalf("warnings = %v", warnings)
				}
			} else if len(warnings) != 0 {
				t.Fatalf("warnings = %v", warnings)
			}
			if image.CPUModel != "" {
				t.Fatalf("host CPU default leaked into image metadata: %q", image.CPUModel)
			}
			if !reflect.DeepEqual(variables, map[string]string{"release": "stable"}) {
				t.Fatalf("caller variables mutated: %v", variables)
			}
		})
	}
}

func TestPackerBuildRejectsUnsupportedArchitecture(t *testing.T) {
	client := packerdry.New(toolpacker.Artifact{})
	builder := NewPackerWithClient(client)
	builder.HostArchitecture = "amd64"
	_, err := builder.Build(t.Context(), buildDirectory(t), nil, nil, domain.ImageRecipe{Arch: "riscv64"})
	want := "image build architecture is unsupported\n  architecture: riscv64\n  hint: use x86_64 or aarch64 image metadata on an amd64 or arm64 host"
	if err == nil || err.Error() != want || !errors.Is(err, architecture.ErrUnsupported) {
		t.Fatalf("error = %v, want %q with architecture cause", err, want)
	}
	if len(client.Actions()) != 0 {
		t.Fatalf("unexpected build: %v", client.Actions())
	}
}
