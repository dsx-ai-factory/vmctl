package cli

import (
	"errors"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	toolip "github.com/awrenn/vm/internal/tool/ip"
	ipdry "github.com/awrenn/vm/internal/tool/ip/dryrun"
	toolpacker "github.com/awrenn/vm/internal/tool/packer/dryrun"
	toolqemu "github.com/awrenn/vm/internal/tool/qemu"
	qemudry "github.com/awrenn/vm/internal/tool/qemu/dryrun"
	toolqemuimg "github.com/awrenn/vm/internal/tool/qemuimg"
	qemuimgdry "github.com/awrenn/vm/internal/tool/qemuimg/dryrun"
	toolssh "github.com/awrenn/vm/internal/tool/ssh"
	sshdry "github.com/awrenn/vm/internal/tool/ssh/dryrun"
	toolwireguard "github.com/awrenn/vm/internal/tool/wireguard"
	wgdry "github.com/awrenn/vm/internal/tool/wireguard/dryrun"
)

func TestGettingStartedStackUpRetriesAfterSecondImageBuildFailure(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer fixture.store.Close()
	stackPath := repositoryPath(t, "examples", "getting-started", "stack.yaml")
	fixture.packer.AddFault(toolpacker.Fault{
		Occurrence: 2,
		Point:      toolpacker.AfterEffect,
		Err:        errors.New("simulated ambiguous worker image build"),
	})

	assertStackUpFailure(t, fixture, stackPath, "image build failed")
	images, err := fixture.store.ListImages(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 1 || images[0].Tag != "getting-started/network" {
		t.Fatalf("images after second build failure = %#v", images)
	}
	if machines, err := fixture.store.List(t.Context()); err != nil || len(machines) != 0 {
		t.Fatalf("machines after image build failure = %#v, %v", machines, err)
	}
	if networks, err := fixture.store.ListNetworks(t.Context()); err != nil || len(networks) != 0 {
		t.Fatalf("networks after image build failure = %#v, %v", networks, err)
	}

	fixture.run(t, "stack", "up", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "network", "ubuntu")
	if actions := fixture.packer.Actions(); len(actions) != 3 {
		t.Fatalf("Packer actions after retry = %#v, want two initial builds and one retry", actions)
	}
	if images, err := fixture.store.ListImages(t.Context()); err != nil || len(images) != 2 {
		t.Fatalf("images after retry = %#v, %v", images, err)
	}
}

func TestGettingStartedStackUpRetriesAfterSecondOverlayFailure(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer fixture.store.Close()
	stackPath := repositoryPath(t, "examples", "getting-started", "stack.yaml")
	fixture.image.AddFault(qemuimgdry.Fault{
		Operation:  toolqemuimg.OperationCreateOverlay,
		Occurrence: 2,
		Point:      qemuimgdry.BeforeEffect,
		Err:        errors.New("simulated worker overlay failure"),
	})

	assertStackUpFailure(t, fixture, stackPath, "machine disk overlay could not be created")
	assertPartialGettingStartedStack(t, fixture)
	if starts := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStart); starts != 1 {
		t.Fatalf("QEMU starts after overlay failure = %d, actions = %#v", starts, fixture.qemu.Actions())
	}

	fixture.run(t, "stack", "up", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "network", "ubuntu")
	if actions := fixture.image.Actions(); len(actions) != 3 {
		t.Fatalf("qemu-img actions after retry = %#v, want two initial overlays and one retry", actions)
	}
	if starts := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStart); starts != 2 {
		t.Fatalf("QEMU starts after retry = %d, actions = %#v", starts, fixture.qemu.Actions())
	}
}

func TestGettingStartedStackUpRetriesAfterSecondQEMUStartFailure(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer fixture.store.Close()
	stackPath := repositoryPath(t, "examples", "getting-started", "stack.yaml")
	fixture.qemu.AddFault(qemudry.Fault{
		Operation:  toolqemu.OperationStart,
		Occurrence: 2,
		Point:      qemudry.BeforeEffect,
		Err:        errors.New("simulated worker QEMU start failure"),
	})

	assertStackUpFailure(t, fixture, stackPath, "machine could not be started")
	assertPartialGettingStartedStack(t, fixture)
	if machines := fixture.qemu.Machines(); len(machines) != 1 {
		t.Fatalf("dry QEMU machines after start failure = %#v", machines)
	}

	fixture.run(t, "stack", "up", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "network", "ubuntu")
	if starts := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStart); starts != 3 {
		t.Fatalf("QEMU start attempts after retry = %d, actions = %#v", starts, fixture.qemu.Actions())
	}
	if machines := fixture.qemu.Machines(); len(machines) != 2 {
		t.Fatalf("dry QEMU machines after retry = %#v", machines)
	}
}

func TestGettingStartedStackUpRetriesAfterSecondTapFailure(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer fixture.store.Close()
	stackPath := repositoryPath(t, "examples", "getting-started", "stack.yaml")
	fixture.ip.AddFault(ipdry.Fault{
		Operation:  toolip.OperationEnsureTap,
		Occurrence: 2,
		Point:      ipdry.BeforeEffect,
		Err:        errors.New("simulated worker TAP failure"),
	})

	assertStackUpFailure(t, fixture, stackPath, "machine network preparation failed")
	assertPartialGettingStartedStack(t, fixture)
	if starts := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStart); starts != 1 {
		t.Fatalf("QEMU starts after TAP failure = %d, actions = %#v", starts, fixture.qemu.Actions())
	}

	fixture.run(t, "stack", "up", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "network", "ubuntu")
	if taps := countIPActions(fixture.ip.Actions(), toolip.OperationEnsureTap); taps != 3 {
		t.Fatalf("TAP attempts after retry = %d, actions = %#v", taps, fixture.ip.Actions())
	}
}

func TestGettingStartedStackUpRetriesReadinessWithoutRestartingMachines(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer fixture.store.Close()
	stackPath := repositoryPath(t, "examples", "getting-started", "stack.yaml")
	fixture.ssh.AddFault(sshdry.Fault{
		Operation:  toolssh.OperationRun,
		Occurrence: 2,
		Point:      sshdry.BeforeEffect,
		Err:        errors.New("simulated worker readiness failure"),
	})

	assertStackUpFailure(t, fixture, stackPath, "probe provider is unavailable")
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "network", "ubuntu")
	ubuntu, err := fixture.store.Resolve(t.Context(), "ubuntu")
	if err != nil {
		t.Fatal(err)
	}
	if ubuntu.ReadinessObservation == nil || ubuntu.ReadinessObservation.Status != domain.ProbeUnavailable {
		t.Fatalf("Ubuntu readiness after provider failure = %#v", ubuntu.ReadinessObservation)
	}

	fixture.run(t, "stack", "up", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "network", "ubuntu")
	if starts := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStart); starts != 2 {
		t.Fatalf("retry restarted machines: QEMU starts = %d, actions = %#v", starts, fixture.qemu.Actions())
	}
	if overlays := len(fixture.image.Actions()); overlays != 2 {
		t.Fatalf("retry recreated machine storage: qemu-img actions = %#v", fixture.image.Actions())
	}
	if actions := fixture.ssh.Actions(); len(actions) != 4 {
		t.Fatalf("readiness actions after retry = %#v, want two initial checks and two retry checks", actions)
	}
}

func TestGettingStartedStackDownRetriesAfterPartialStop(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer fixture.store.Close()
	stackPath := repositoryPath(t, "examples", "getting-started", "stack.yaml")
	fixture.run(t, "stack", "up", "-f", stackPath)
	fixture.qemu.AddFault(qemudry.Fault{
		Operation:  toolqemu.OperationStop,
		Occurrence: 2,
		Point:      qemudry.BeforeEffect,
		Err: &toolqemu.ControlError{
			Operation: "request shutdown",
			Cause:     errors.New("simulated gateway stop failure"),
		},
	})

	_, stderr, code := fixture.invoke(t, "stack", "down", "-f", stackPath)
	if code == 0 || !strings.Contains(stderr, "machine control channel is unavailable") {
		t.Fatalf("partial stack down = code %d, stderr %q", code, stderr)
	}
	assertGettingStartedMachineState(t, fixture, "ubuntu", domain.MachineStopped)
	assertGettingStartedMachineState(t, fixture, "network", domain.MachineRunning)

	fixture.run(t, "stack", "down", "-f", stackPath)
	if machines, err := fixture.store.List(t.Context()); err != nil || len(machines) != 0 {
		t.Fatalf("machines after stack-down retry = %#v, %v", machines, err)
	}
	if _, err := fixture.store.ResolveNetwork(t.Context(), "lab"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("lab lookup after stack-down retry = %v", err)
	}
	if stops := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStop); stops != 3 {
		t.Fatalf("QEMU stop attempts after retry = %d, actions = %#v", stops, fixture.qemu.Actions())
	}
}

func TestGettingStartedPairReconcileRetriesAfterWireGuardFailure(t *testing.T) {
	hostA, hostB := newDryToolFixture(t), newDryToolFixture(t)
	defer hostA.store.Close()
	defer hostB.store.Close()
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
	_, stderr, code := fixture.invoke(t, "stack", "up", "-f", stackPath)
	if code == 0 || !strings.Contains(stderr, summary) {
		t.Fatalf("failed stack up = code %d, stderr %q; want %q", code, stderr, summary)
	}
}

func assertPartialGettingStartedStack(t *testing.T, fixture dryToolFixture) {
	t.Helper()
	network, err := fixture.store.Resolve(t.Context(), "network")
	if err != nil || network.Stack != "getting-started" || network.State != domain.MachineRunning {
		t.Fatalf("completed network machine = %#v, %v", network, err)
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
