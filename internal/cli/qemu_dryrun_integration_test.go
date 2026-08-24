// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	qemubackend "github.com/awrenn/vm/internal/backend/qemu"
	toolqemu "github.com/awrenn/vm/internal/clients/qemu"
	qemudryrun "github.com/awrenn/vm/internal/clients/qemu/dryrun"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
)

func TestCLIMachineLifecycleUsesDryQEMUWithRealState(t *testing.T) {
	stateDir := t.TempDir()
	seedMachine(t, stateDir, domain.Machine{ID: "machine-id", Name: "node", Arch: "x86_64", CPUs: 2, MemoryMiB: 1024, State: domain.MachineStopped})
	client := qemudryrun.New(t.TempDir())

	for _, command := range [][]string{{"start", "node"}, {"freeze", "node"}, {"unfreeze", "node"}, {"stop", "node"}} {
		stdout, stderr, code := runWithDryQEMU(t, stateDir, client, command...)
		if code != 0 || strings.TrimSpace(stdout) != "machine-id" || stderr != "" {
			t.Fatalf("vm %v = code %d, stdout %q, stderr %q", command, code, stdout, stderr)
		}
	}
	machine := resolveMachine(t, stateDir, "node")
	if machine.State != domain.MachineStopped || machine.Runtime != nil {
		t.Fatalf("machine after lifecycle = %#v", machine)
	}
	actions := client.Actions()
	want := []toolqemu.Operation{
		toolqemu.OperationStart,
		toolqemu.OperationObserve, toolqemu.OperationPause,
		toolqemu.OperationObserve, toolqemu.OperationResume,
		toolqemu.OperationObserve, toolqemu.OperationStop,
	}
	if len(actions) != len(want) {
		t.Fatalf("QEMU actions = %#v", actions)
	}
	for index := range want {
		if actions[index].Operation != want[index] || actions[index].MachineID != "machine-id" {
			t.Fatalf("QEMU action %d = %#v, want %s", index, actions[index], want[index])
		}
	}
}

func TestCLIQEMUFailureBeforeEffectLeavesRealStateUnchanged(t *testing.T) {
	stateDir := t.TempDir()
	seedMachine(t, stateDir, domain.Machine{ID: "machine-id", Name: "node", Arch: "x86_64", CPUs: 2, MemoryMiB: 1024, State: domain.MachineStopped})
	client := qemudryrun.New(t.TempDir())
	cause := errors.New("simulated launcher failure")
	client.AddFault(qemudryrun.Fault{Operation: toolqemu.OperationStart, Occurrence: 1, Point: qemudryrun.BeforeEffect, Err: cause})

	stdout, stderr, code := runWithDryQEMU(t, stateDir, client, "start", "node")
	if code == 0 || stdout != "" || !strings.Contains(stderr, "machine could not be started") {
		t.Fatalf("failed start = code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	machine := resolveMachine(t, stateDir, "node")
	if machine.State != domain.MachineStopped || machine.Runtime != nil {
		t.Fatalf("machine after failed start = %#v", machine)
	}
	if len(client.Machines()) != 0 {
		t.Fatalf("dry QEMU state after pre-effect failure = %#v", client.Machines())
	}
}

func runWithDryQEMU(t *testing.T, stateDir string, client *qemudryrun.Client, args ...string) (string, string, int) {
	t.Helper()
	var stdout, stderr bytes.Buffer
	command := newTestCLI(&stdout, &stderr)
	command.Backend = qemubackend.NewWithClient(client)
	command.Network = nil
	code := command.Run(t.Context(), append([]string{"--state-dir", stateDir}, args...))
	return stdout.String(), stderr.String(), code
}

func seedMachine(t *testing.T, stateDir string, machine domain.Machine) {
	t.Helper()
	store := state.MustNew(stateDir)
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func resolveMachine(t *testing.T, stateDir, target string) domain.Machine {
	t.Helper()
	store := state.MustNew(stateDir)
	defer closeTestStore(t, store)
	machine, err := store.Resolve(t.Context(), target)
	if err != nil {
		t.Fatal(err)
	}
	return machine
}
