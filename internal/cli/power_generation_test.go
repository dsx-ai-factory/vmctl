// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package cli

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/state"
)

// vm inspect reports the machine's power generation, and vm commands that
// change power advance it.
func TestInspectReportsThePowerGenerationAcrossCommands(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := newTestCLI(&stdout, &stderr)
	c.Store = state.MustNew(t.TempDir())
	c.Builder = fakeImageBuilder{image: domain.Image{DiskPath: "/images/base.qcow2", Arch: "x86_64", CPUs: 1, MemoryMiB: 512}}
	c.Disk = fakeDiskCloner{path: "/machines/node/disk.qcow2"}
	c.Backend, c.Network, c.Reconciler = &fakeVMBackend{}, nil, nil
	run := func(arguments ...string) int {
		t.Helper()
		stdout.Reset()
		stderr.Reset()
		return c.Run(t.Context(), arguments)
	}
	inspect := func() int64 {
		t.Helper()
		if code := run("inspect", "node"); code != 0 {
			t.Fatalf("inspect = %d: %s", code, stderr.String())
		}
		var machine struct {
			PowerGeneration *int64 `json:"power_generation"`
		}
		if err := json.Unmarshal(stdout.Bytes(), &machine); err != nil || machine.PowerGeneration == nil {
			t.Fatalf("inspect output %q: %v", stdout.String(), err)
		}
		return *machine.PowerGeneration
	}
	if code := run("build", "-t", "demo/base", "."); code != 0 {
		t.Fatalf("build = %d: %s", code, stderr.String())
	}
	if code := run("create", "--name", "node", "--image", "demo/base"); code != 0 {
		t.Fatalf("create = %d: %s", code, stderr.String())
	}
	previous := inspect()
	if previous != 0 {
		t.Fatalf("a machine that never ran has power generation %d", previous)
	}
	for _, step := range []struct {
		arguments []string
		succeeds  bool
		advances  bool
	}{
		{[]string{"start", "node"}, true, true},
		{[]string{"start", "node"}, false, false},
		{[]string{"pause", "node"}, true, false},
		{[]string{"unpause", "node"}, true, false},
		{[]string{"restart", "node"}, true, true},
		{[]string{"stop", "node"}, true, true},
		{[]string{"start", "node"}, true, true},
		{[]string{"kill", "node"}, true, true},
		{[]string{"kill", "node"}, true, false},
	} {
		code := run(step.arguments...)
		if step.succeeds != (code == 0) {
			t.Fatalf("%v = %d: %s", step.arguments, code, stderr.String())
		}
		current := inspect()
		if step.advances != (current > previous) || current < previous {
			t.Fatalf("%v moved power generation from %d to %d, want advance=%v", step.arguments, previous, current, step.advances)
		}
		previous = current
	}
}
