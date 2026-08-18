package cli

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	qemubackend "github.com/awrenn/vm/internal/backend/qemu"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
	toolqemu "github.com/awrenn/vm/internal/tool/qemu"
	qemudryrun "github.com/awrenn/vm/internal/tool/qemu/dryrun"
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
	command := New(&stdout, &stderr)
	command.Backend = qemubackend.NewWithClient(client)
	command.Network = nil
	code := command.Run(context.Background(), append([]string{"--state-dir", stateDir}, args...))
	return stdout.String(), stderr.String(), code
}

func seedMachine(t *testing.T, stateDir string, machine domain.Machine) {
	t.Helper()
	store := state.New(stateDir)
	if err := store.Add(context.Background(), machine); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func resolveMachine(t *testing.T, stateDir, target string) domain.Machine {
	t.Helper()
	store := state.New(stateDir)
	defer store.Close()
	machine, err := store.Resolve(context.Background(), target)
	if err != nil {
		t.Fatal(err)
	}
	return machine
}
