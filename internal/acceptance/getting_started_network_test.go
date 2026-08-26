// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"path/filepath"
	"testing"

	vmstack "github.com/nvidia-dev/vmctl/internal/stack"
)

func TestReusableLibraryStackConfiguration(t *testing.T) {
	root := filepath.Join("..", "..")
	stackPath := filepath.Join("testdata", "reusable-library", "stack.yaml")
	config, err := vmstack.Load(stackPath)
	if err != nil {
		t.Fatal(err)
	}
	if config.Version != vmstack.FormatVersionV2 {
		t.Fatalf("stack version = %q, want %q", config.Version, vmstack.FormatVersionV2)
	}
	for name, tag := range map[string]string{"nat": "library/nat", "dhcp": "library/dhcp"} {
		machine := config.VMs[name]
		if machine.Image != tag || machine.ImageBuild == nil {
			t.Fatalf("%s image = %#v, want build for %s", name, machine, tag)
		}
		wantPath := filepath.Join(root, "library", name)
		wantPath, err = filepath.Abs(wantPath)
		if err != nil {
			t.Fatal(err)
		}
		if machine.ImageBuild.Path != wantPath {
			t.Fatalf("%s build path = %q, want %q", name, machine.ImageBuild.Path, wantPath)
		}
	}
	ubuntu := config.VMs["ubuntu"]
	if ubuntu.Image != "library/ubuntu-26.04-amd64" || ubuntu.ImageBuild != nil {
		t.Fatalf("Ubuntu image = %#v", ubuntu)
	}
	if len(config.VMs) != 3 {
		t.Fatalf("machines = %#v, want nat, dhcp, and ubuntu", config.VMs)
	}
}
