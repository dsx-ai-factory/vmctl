// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"errors"
	"strings"
	"testing"

	toolip "github.com/awrenn/vm/internal/clients/ip"
	ipdry "github.com/awrenn/vm/internal/clients/ip/dryrun"
	toolpacker "github.com/awrenn/vm/internal/clients/packer/dryrun"
	toolqemu "github.com/awrenn/vm/internal/clients/qemu"
	qemudry "github.com/awrenn/vm/internal/clients/qemu/dryrun"
	toolqemuimg "github.com/awrenn/vm/internal/clients/qemuimg"
	qemuimgdry "github.com/awrenn/vm/internal/clients/qemuimg/dryrun"
	toolssh "github.com/awrenn/vm/internal/clients/ssh"
	sshdry "github.com/awrenn/vm/internal/clients/ssh/dryrun"
	toolwireguard "github.com/awrenn/vm/internal/clients/wireguard"
	wgdry "github.com/awrenn/vm/internal/clients/wireguard/dryrun"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
)

func TestGettingStartedStackUpRetriesAfterSecondImageBuildFailure(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	stackPath := testStackPath(t, "getting-started", "stack.yaml")
	prepareGettingStartedRoot(t, fixture)
	fixture.packer.AddFault(toolpacker.Fault{
		Occurrence: 3,
		Point:      toolpacker.AfterEffect,
		Err:        errors.New("simulated ambiguous NAT image build"),
	})

	assertStackUpFailure(t, fixture, stackPath, "image build failed")
	images, err := fixture.store.ListImages(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 2 || images[0].Tag != "library/dhcp" || images[1].Tag != "library/ubuntu-26.04-amd64" {
		t.Fatalf("images after second build failure = %#v", images)
	}
	if machines, err := fixture.store.List(t.Context()); err != nil || len(machines) != 0 {
		t.Fatalf("machines after image build failure = %#v, %v", machines, err)
	}
	if networks, err := fixture.store.ListNetworks(t.Context()); err != nil || len(networks) != 0 {
		t.Fatalf("networks after image build failure = %#v, %v", networks, err)
	}

	fixture.run(t, "stack", "up", "--build", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "nat", "dhcp", "ubuntu")
	if actions := fixture.packer.Actions(); len(actions) != 5 {
		t.Fatalf("Packer actions after retry = %#v, want root plus both child builds on the initial and retry attempts", actions)
	}
	if images, err := fixture.store.ListImages(t.Context()); err != nil || len(images) != 4 {
		t.Fatalf("images after retry = %#v, %v", images, err)
	}
}

func TestGettingStartedStackUpRetriesAfterSecondOverlayFailure(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	stackPath := testStackPath(t, "getting-started", "stack.yaml")
	prepareGettingStartedRoot(t, fixture)
	fixture.image.AddFault(qemuimgdry.Fault{
		Operation:  toolqemuimg.OperationCreateOverlay,
		Occurrence: 3,
		Point:      qemuimgdry.BeforeEffect,
		Err:        errors.New("simulated Ubuntu overlay failure"),
	})

	assertStackUpFailure(t, fixture, stackPath, "machine disk overlay could not be created")
	assertPartialGettingStartedStack(t, fixture)
	if starts := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStart); starts != 2 {
		t.Fatalf("QEMU starts after overlay failure = %d, actions = %#v", starts, fixture.qemu.Actions())
	}

	fixture.run(t, "stack", "up", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "nat", "dhcp", "ubuntu")
	if actions := fixture.image.Actions(); countQEMUImageActions(actions, toolqemuimg.OperationCreateOverlay) != 4 {
		t.Fatalf("qemu-img actions after retry = %#v, want three initial overlays and one retry", actions)
	}
	if starts := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStart); starts != 3 {
		t.Fatalf("QEMU starts after retry = %d, actions = %#v", starts, fixture.qemu.Actions())
	}
}

func TestGettingStartedStackUpRetriesAfterSecondQEMUStartFailure(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	stackPath := testStackPath(t, "getting-started", "stack.yaml")
	prepareGettingStartedRoot(t, fixture)
	fixture.qemu.AddFault(qemudry.Fault{
		Operation:  toolqemu.OperationStart,
		Occurrence: 3,
		Point:      qemudry.BeforeEffect,
		Err:        errors.New("simulated Ubuntu QEMU start failure"),
	})

	assertStackUpFailure(t, fixture, stackPath, "machine could not be started")
	assertPartialGettingStartedStack(t, fixture)
	if machines := fixture.qemu.Machines(); len(machines) != 2 {
		t.Fatalf("dry QEMU machines after start failure = %#v", machines)
	}

	fixture.run(t, "stack", "up", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "nat", "dhcp", "ubuntu")
	if starts := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStart); starts != 4 {
		t.Fatalf("QEMU start attempts after retry = %d, actions = %#v", starts, fixture.qemu.Actions())
	}
	if machines := fixture.qemu.Machines(); len(machines) != 3 {
		t.Fatalf("dry QEMU machines after retry = %#v", machines)
	}
}

func TestGettingStartedStackUpReportsCleanupFailureAndRetries(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	stackPath := testStackPath(t, "getting-started", "stack.yaml")
	prepareGettingStartedRoot(t, fixture)
	fixture.qemu.AddFault(qemudry.Fault{
		Operation:  toolqemu.OperationStart,
		Occurrence: 3,
		Point:      qemudry.BeforeEffect,
		Err:        errors.New("simulated Ubuntu QEMU start failure"),
	})
	fixture.ip.AddFault(ipdry.Fault{
		Operation:  toolip.OperationDeleteTap,
		Occurrence: 1,
		Point:      ipdry.BeforeEffect,
		Err:        errors.New("simulated Ubuntu TAP cleanup failure"),
	})

	_, stderr, code := fixture.invoke(t, "stack", "up", "--build", "-f", stackPath)
	want := "Waiting for vm nat to be ready...\n" +
		"Waiting for vm dhcp to be ready...\n" +
		"vm: machine runtime and saved state may disagree\n" +
		"  machine: ubuntu\n" +
		"  operation: start\n" +
		"  saved state: stopped\n" +
		"  possible runtime state: partially started\n" +
		"  hint: run 'vm inspect ubuntu' before retrying\n"
	if code != 1 || stderr != want {
		t.Fatalf("stack up with cleanup failure = code %d, stderr %q; want code 1, stderr %q", code, stderr, want)
	}
	assertGettingStartedMachineState(t, fixture, "nat", domain.MachineRunning)
	assertGettingStartedMachineState(t, fixture, "dhcp", domain.MachineRunning)
	assertGettingStartedMachineState(t, fixture, "ubuntu", domain.MachineStopped)
	if machines := fixture.qemu.Machines(); len(machines) != 2 {
		t.Fatalf("dry QEMU machines after start and cleanup failure = %#v", machines)
	}
	if namespaces := fixture.ip.Namespaces(); len(namespaces) != 1 {
		t.Fatalf("dry namespaces after start and cleanup failure = %#v", namespaces)
	} else {
		for _, namespace := range namespaces {
			if !namespace.Alive || len(namespace.Taps) != 3 {
				t.Fatalf("shared namespace after TAP cleanup failure = %#v", namespace)
			}
		}
	}

	fixture.run(t, "stack", "up", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "nat", "dhcp", "ubuntu")
	if starts := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStart); starts != 4 {
		t.Fatalf("QEMU start attempts after cleanup retry = %d, actions = %#v", starts, fixture.qemu.Actions())
	}
	if deletes := countIPActions(fixture.ip.Actions(), toolip.OperationDeleteTap); deletes != 1 {
		t.Fatalf("TAP cleanup attempts after retry = %d, actions = %#v", deletes, fixture.ip.Actions())
	}
}

func TestGettingStartedStackUpRetainsSimultaneousCleanupFailuresAndRetries(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	stackPath := testStackPath(t, "getting-started", "stack.yaml")
	prepareGettingStartedRoot(t, fixture)
	fixture.qemu.AddFault(qemudry.Fault{
		Operation:  toolqemu.OperationStart,
		Occurrence: 1,
		Point:      qemudry.BeforeEffect,
		Err:        errors.New("simulated NAT QEMU start failure"),
	})
	fixture.ip.AddFault(ipdry.Fault{
		Operation:  toolip.OperationDeleteTap,
		Occurrence: 1,
		Point:      ipdry.BeforeEffect,
		Err:        errors.New("simulated NAT TAP cleanup failure"),
	})
	fixture.ip.AddFault(ipdry.Fault{
		Operation:  toolip.OperationStopNamespace,
		Occurrence: 1,
		Point:      ipdry.BeforeEffect,
		Err:        errors.New("simulated NAT namespace cleanup failure"),
	})

	_, stderr, code := fixture.invoke(t, "stack", "up", "--build", "-f", stackPath)
	want := "vm: machine runtime and saved state may disagree\n" +
		"  machine: nat\n" +
		"  operation: start\n" +
		"  saved state: stopped\n" +
		"  possible runtime state: partially started\n" +
		"  hint: run 'vm inspect nat' before retrying\n"
	if code != 1 || stderr != want {
		t.Fatalf("stack up with simultaneous cleanup failures = code %d, stderr %q; want code 1, stderr %q", code, stderr, want)
	}
	assertGettingStartedMachineState(t, fixture, "nat", domain.MachineStopped)
	if _, err := fixture.store.Resolve(t.Context(), "dhcp"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("DHCP lookup after NAT cleanup failures = %v", err)
	}
	if _, err := fixture.store.Resolve(t.Context(), "ubuntu"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("Ubuntu lookup after NAT cleanup failures = %v", err)
	}
	lab, err := fixture.store.ResolveNetwork(t.Context(), "lab")
	if err != nil || lab.NamespacePID == 0 {
		t.Fatalf("saved lab network after namespace cleanup failure = %#v, %v", lab, err)
	}
	namespace := fixture.ip.Namespaces()[lab.NamespacePID]
	if !namespace.Alive || len(namespace.Taps) != 1 {
		t.Fatalf("dry namespace after simultaneous cleanup failures = %#v", namespace)
	}
	if deletes := countIPActions(fixture.ip.Actions(), toolip.OperationDeleteTap); deletes != 1 {
		t.Fatalf("TAP cleanup attempts = %d, actions = %#v", deletes, fixture.ip.Actions())
	}
	if stops := countIPActions(fixture.ip.Actions(), toolip.OperationStopNamespace); stops != 1 {
		t.Fatalf("namespace cleanup attempts = %d, actions = %#v", stops, fixture.ip.Actions())
	}

	fixture.run(t, "stack", "up", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "nat", "dhcp", "ubuntu")
	if starts := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStart); starts != 4 {
		t.Fatalf("QEMU start attempts after simultaneous cleanup retry = %d, actions = %#v", starts, fixture.qemu.Actions())
	}
	if current, resolveErr := fixture.store.ResolveNetwork(t.Context(), "lab"); resolveErr != nil || current.NamespacePID != lab.NamespacePID {
		t.Fatalf("lab namespace anchor changed across retry = %#v, %v; want PID %d", current, resolveErr, lab.NamespacePID)
	}
}

func TestGettingStartedStackUpRetriesAfterSecondTapFailure(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	stackPath := testStackPath(t, "getting-started", "stack.yaml")
	prepareGettingStartedRoot(t, fixture)
	fixture.ip.AddFault(ipdry.Fault{
		Operation:  toolip.OperationEnsureTap,
		Occurrence: 3,
		Point:      ipdry.BeforeEffect,
		Err:        errors.New("simulated Ubuntu TAP failure"),
	})

	assertStackUpFailure(t, fixture, stackPath, "machine network preparation failed")
	assertPartialGettingStartedStack(t, fixture)
	if starts := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStart); starts != 2 {
		t.Fatalf("QEMU starts after TAP failure = %d, actions = %#v", starts, fixture.qemu.Actions())
	}

	fixture.run(t, "stack", "up", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "nat", "dhcp", "ubuntu")
	if taps := countIPActions(fixture.ip.Actions(), toolip.OperationEnsureTap); taps != 4 {
		t.Fatalf("TAP attempts after retry = %d, actions = %#v", taps, fixture.ip.Actions())
	}
}

func TestGettingStartedStackUpRetriesReadinessWithoutRestartingMachines(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	stackPath := testStackPath(t, "getting-started", "stack.yaml")
	prepareGettingStartedRoot(t, fixture)
	fixture.ssh.AddFault(sshdry.Fault{
		Operation:  toolssh.OperationRun,
		Occurrence: 3,
		Point:      sshdry.BeforeEffect,
		Err:        errors.New("simulated Ubuntu readiness failure"),
	})

	assertStackUpFailure(t, fixture, stackPath, "SSH readiness command could not be started")
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "nat", "dhcp", "ubuntu")
	ubuntu, err := fixture.store.Resolve(t.Context(), "ubuntu")
	if err != nil {
		t.Fatal(err)
	}
	if ubuntu.ReadinessObservation == nil || ubuntu.ReadinessObservation.Status != domain.ProbeUnavailable {
		t.Fatalf("Ubuntu readiness after provider failure = %#v", ubuntu.ReadinessObservation)
	}

	fixture.run(t, "stack", "up", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "nat", "dhcp", "ubuntu")
	if starts := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStart); starts != 3 {
		t.Fatalf("retry restarted machines: QEMU starts = %d, actions = %#v", starts, fixture.qemu.Actions())
	}
	if overlays := countQEMUImageActions(fixture.image.Actions(), toolqemuimg.OperationCreateOverlay); overlays != 3 {
		t.Fatalf("retry recreated machine storage: qemu-img actions = %#v", fixture.image.Actions())
	}
	if actions := fixture.ssh.Actions(); len(actions) != 6 {
		t.Fatalf("readiness actions after retry = %#v, want three initial checks and three retry checks", actions)
	}
}

func TestGettingStartedStackDownRetriesAfterPartialStop(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	stackPath := testStackPath(t, "getting-started", "stack.yaml")
	prepareGettingStartedRoot(t, fixture)
	fixture.run(t, "stack", "up", "--build", "-f", stackPath)
	fixture.qemu.AddFault(qemudry.Fault{
		Operation:  toolqemu.OperationStop,
		Occurrence: 2,
		Point:      qemudry.BeforeEffect,
		Err: &toolqemu.ControlError{
			Operation: "request shutdown",
			Cause:     errors.New("simulated DHCP stop failure"),
		},
	})

	_, stderr, code := fixture.invoke(t, "stack", "down", "-f", stackPath)
	if code == 0 || !strings.Contains(stderr, "machine control channel is unavailable") {
		t.Fatalf("partial stack down = code %d, stderr %q", code, stderr)
	}
	assertGettingStartedMachineState(t, fixture, "ubuntu", domain.MachineStopped)
	assertGettingStartedMachineState(t, fixture, "dhcp", domain.MachineRunning)
	assertGettingStartedMachineState(t, fixture, "nat", domain.MachineRunning)

	fixture.run(t, "stack", "down", "-f", stackPath)
	if machines, err := fixture.store.List(t.Context()); err != nil || len(machines) != 0 {
		t.Fatalf("machines after stack-down retry = %#v, %v", machines, err)
	}
	if _, err := fixture.store.ResolveNetwork(t.Context(), "lab"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("lab lookup after stack-down retry = %v", err)
	}
	if stops := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStop); stops != 4 {
		t.Fatalf("QEMU stop attempts after retry = %d, actions = %#v", stops, fixture.qemu.Actions())
	}
}

func TestGettingStartedPairReconcileRetriesAfterWireGuardFailure(t *testing.T) {
	hostA, hostB := newDryToolFixture(t), newDryToolFixture(t)
	defer closeTestStore(t, hostA.store)
	defer closeTestStore(t, hostB.store)
	for _, fixture := range []*dryToolFixture{&hostA, &hostB} {
		fixture.cli.PairEndpointCheck = gettingStartedEndpointCheck{}
		fixture.pairs.EffectiveUID = func() int { return 0 }
		fixture.run(t, "network", "create", "lab")
	}
	hostB.wireguard.AddFault(wgdry.Fault{
		Operation:  toolwireguard.OperationConfigure,
		Occurrence: 1,
		Point:      wgdry.BeforeEffect,
		Err:        errors.New("simulated WireGuard configuration failure"),
	})

	pairGettingStartedNetworks(t, &hostA, &hostB, "lab", "192.0.2.10:51820")
	if actions := hostB.wireguard.Actions(); countWireGuardActions(actions, toolwireguard.OperationConfigure) != 2 {
		t.Fatalf("responder WireGuard actions after reconcile retry = %#v", actions)
	}
	pair, err := hostB.store.NetworkPairForNetwork(t.Context(), mustNetwork(t, &hostB, "lab").ID)
	if err != nil {
		t.Fatal(err)
	}
	if pair.ApplyState != domain.PairApplied {
		t.Fatalf("responder pair after reconcile retry = %#v", pair)
	}
}

func assertStackUpFailure(t *testing.T, fixture dryToolFixture, stackPath, summary string) {
	t.Helper()
	_, stderr, code := fixture.invoke(t, "stack", "up", "--build", "-f", stackPath)
	if code == 0 || !strings.Contains(stderr, summary) {
		t.Fatalf("failed stack up = code %d, stderr %q; want %q", code, stderr, summary)
	}
}

func assertPartialGettingStartedStack(t *testing.T, fixture dryToolFixture) {
	t.Helper()
	for _, name := range []string{"nat", "dhcp"} {
		machine, err := fixture.store.Resolve(t.Context(), name)
		if err != nil || machine.Stack != "getting-started" || machine.State != domain.MachineRunning {
			t.Fatalf("completed %s machine = %#v, %v", name, machine, err)
		}
	}
	if _, err := fixture.store.Resolve(t.Context(), "ubuntu"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("Ubuntu lookup after partial stack up = %v", err)
	}
	if lab, err := fixture.store.ResolveNetwork(t.Context(), "lab"); err != nil || lab.Stack != "getting-started" {
		t.Fatalf("retained lab network = %#v, %v", lab, err)
	}
}

func assertGettingStartedMachineState(t *testing.T, fixture dryToolFixture, name string, state domain.MachineState) {
	t.Helper()
	machine, err := fixture.store.Resolve(t.Context(), name)
	if err != nil || machine.State != state {
		t.Fatalf("machine %s = %#v, %v; want %s", name, machine, err, state)
	}
}

func countIPActions(actions []toolip.Action, operation toolip.Operation) int {
	count := 0
	for _, action := range actions {
		if action.Operation == operation {
			count++
		}
	}
	return count
}
