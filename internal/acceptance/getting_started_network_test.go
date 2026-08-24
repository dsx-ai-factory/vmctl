// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package acceptance

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	vmstack "github.com/awrenn/vm/internal/stack"
)

func TestGettingStartedConsumesReusableLibraryImages(t *testing.T) {
	root := filepath.Join("..", "..")
	stackPath := filepath.Join(root, "examples", "getting-started", "stack.yaml")
	for _, path := range []string{
		stackPath,
		filepath.Join(root, "internal", "cli", "testdata", "getting-started", "stack.yaml"),
	} {
		config, err := vmstack.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if config.Version != vmstack.FormatVersionV2 {
			t.Fatalf("getting-started version in %s = %q, want %q", path, config.Version, vmstack.FormatVersionV2)
		}
		for name, tag := range map[string]string{"nat": "library/nat", "dhcp": "library/dhcp"} {
			machine := config.VMs[name]
			if machine.Image != tag || machine.ImageBuild == nil {
				t.Fatalf("getting-started %s image in %s = %#v, want build for %s", name, path, machine, tag)
			}
			wantPath := filepath.Join(root, "library", name)
			wantPath, err = filepath.Abs(wantPath)
			if err != nil {
				t.Fatal(err)
			}
			if machine.ImageBuild.Path != wantPath {
				t.Fatalf("getting-started %s build path in %s = %q, want %q", name, path, machine.ImageBuild.Path, wantPath)
			}
		}
		ubuntu := config.VMs["ubuntu"]
		if ubuntu.Image != "library/ubuntu-26.04-amd64" || ubuntu.ImageBuild != nil {
			t.Fatalf("getting-started Ubuntu image in %s = %#v", path, ubuntu)
		}
		if len(config.VMs) != 3 {
			t.Fatalf("getting-started machines in %s = %#v, want nat, dhcp, and ubuntu", path, config.VMs)
		}
	}

	guidePath := filepath.Join(root, "GETTING_STARTED.md")
	guide, err := os.ReadFile(guidePath)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"vm image build \\",
		"-t library/ubuntu-26.04-amd64",
		"vm stack up --build -f examples/getting-started/stack.yaml",
		"Recipes declare their parent, but `vm` never recursively builds or pulls",
	} {
		if !strings.Contains(string(guide), want) {
			t.Fatalf("%s missing reusable-image instruction %q", guidePath, want)
		}
	}
}
