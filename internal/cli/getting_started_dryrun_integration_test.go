// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"context"
	"errors"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	toolqemu "github.com/awrenn/vm/internal/clients/qemu"
	toolssh "github.com/awrenn/vm/internal/clients/ssh"
	toolwireguard "github.com/awrenn/vm/internal/clients/wireguard"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/host"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/pairing"
)

type gettingStartedHostReadiness struct{}

func (gettingStartedHostReadiness) Inspect(context.Context) (host.ReadinessReport, error) {
	return host.ReadinessReport{Ready: true, Checks: []host.Check{
		{Name: "linux", Required: true, OK: true, Detail: "dry Linux host"},
		{Name: "qemu", Required: true, OK: true, Detail: "dry QEMU client"},
	}}, nil
}

type gettingStartedEndpointCheck struct{}

func (gettingStartedEndpointCheck) Check(netip.AddrPort) error { return nil }

func prepareGettingStartedRoot(t *testing.T, fixture dryToolFixture) {
	t.Helper()
	fixture.run(t, "image", "build", "-t", "library/ubuntu-26.04-amd64", fixture.buildDir)
}

func TestGettingStartedSingleHostCommandsUseDryClients(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	fixture.cli.HostReadiness = gettingStartedHostReadiness{}
	stackPath := testStackPath(t, "getting-started", "stack.yaml")

	fixture.run(t, "doctor")
	if !strings.Contains(fixture.stdout.String(), "linux") || !strings.Contains(fixture.stdout.String(), "dry QEMU client") {
		t.Fatalf("doctor output = %q", fixture.stdout.String())
	}
	fixture.run(t, "stack", "validate", "-f", stackPath)
	if !strings.Contains(fixture.stdout.String(), "is valid") {
		t.Fatalf("stack validate output = %q", fixture.stdout.String())
	}
	fixture.run(t, "stack", "config", "-f", stackPath)
	for _, want := range []string{"name: getting-started", "library/nat", "library/dhcp", "library/ubuntu-26.04-amd64"} {
		if !strings.Contains(fixture.stdout.String(), want) {
			t.Fatalf("stack config output is missing %q: %q", want, fixture.stdout.String())
		}
	}

	prepareGettingStartedRoot(t, fixture)
	fixture.run(t, "stack", "up", "--build", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "nat", "dhcp", "ubuntu")
	if len(fixture.packer.Actions()) != 3 || countQEMUImageActions(fixture.image.Actions(), "qemu-img.inspect") != 3 || countQEMUImageActions(fixture.image.Actions(), "qemu-img.create-overlay") != 3 {
		t.Fatalf("initial stack effects: Packer = %#v, qemu-img = %#v", fixture.packer.Actions(), fixture.image.Actions())
	}
	if starts := countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationStart); starts != 3 {
		t.Fatalf("QEMU starts = %d, actions = %#v", starts, fixture.qemu.Actions())
	}

	fixture.run(t, "stack", "ps", "-f", stackPath)
	assertOutputContains(t, fixture.stdout.String(), "nat", "dhcp", "ubuntu", "running")
	fixture.run(t, "network", "inspect", "lab")
	assertOutputContains(t, fixture.stdout.String(), "NAME    lab", "MTU     1500")
	fixture.run(t, "list")
	assertOutputContains(t, fixture.stdout.String(), "nat", "dhcp", "ubuntu", "running")

	guideShells := []struct {
		machine string
		command []string
	}{
		{machine: "ubuntu"},
		{machine: "ubuntu", command: []string{"ip", "-4", "-o", "address", "show"}},
		{machine: "ubuntu", command: []string{"ip", "route"}},
		{machine: "ubuntu", command: []string{"ping", "-c", "3", "10.78.0.1"}},
		{machine: "ubuntu", command: []string{"getent", "ahostsv4", "cloud-images.ubuntu.com"}},
		{machine: "nat", command: []string{"sh", "-c", `mkdir -p /tmp/getting-started-web && printf "%s\n" "Hello from the VM" > /tmp/getting-started-web/index.html`}},
		{machine: "nat", command: []string{"sudo", "systemd-run", "--unit=getting-started-web", "--property=WorkingDirectory=/tmp/getting-started-web", "--", "python3", "-m", "http.server", "8080"}},
		{machine: "nat", command: []string{"curl", "--fail", "--silent", "--show-error", "--retry", "10", "--retry-delay", "1", "--retry-all-errors", "--output", "/dev/null", "http://127.0.0.1:8080/"}},
	}
	for _, shell := range guideShells {
		arguments := []string{"shell", shell.machine}
		if shell.command != nil {
			arguments = append(arguments, "--")
			arguments = append(arguments, shell.command...)
		}
		fixture.run(t, arguments...)
	}
	assertGuideShellActions(t, fixture, guideShells)

	fixture.run(t, "publish", "8080:nat:8080")
	assertOutputContains(t, fixture.stdout.String(), "127.0.0.1:8080", "nat:8080/tcp")
	fixture.run(t, "publish", "list", "nat")
	assertOutputContains(t, fixture.stdout.String(), "127.0.0.1:8080", "nat", "8080", "tcp")
	fixture.run(t, "unpublish", "8080/tcp")
	if countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationPublishPort) != 1 ||
		countQEMUActions(fixture.qemu.Actions(), toolqemu.OperationUnpublishPort) != 1 {
		t.Fatalf("publication actions = %#v", fixture.qemu.Actions())
	}

	fixture.run(t, "stop", "ubuntu")
	fixture.run(t, "list")
	assertOutputContains(t, fixture.stdout.String(), "ubuntu", "stopped")
	fixture.run(t, "start", "ubuntu")
	fixture.run(t, "stack", "up", "-f", stackPath)
	fixture.run(t, "shell", "ubuntu", "--", "uptime")
	fixture.run(t, "stack", "stop", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineStopped, "nat", "dhcp", "ubuntu")
	fixture.run(t, "stack", "up", "-f", stackPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "nat", "dhcp", "ubuntu")

	fixture.run(t, "network", "create", "sandbox")
	fixture.run(t, "network", "inspect", "sandbox")
	assertOutputContains(t, fixture.stdout.String(), "NAME    sandbox", "MTU     1500")
	fixture.run(t, "network", "list")
	assertOutputContains(t, fixture.stdout.String(), "lab", "sandbox")
	fixture.run(t, "network", "destroy", "sandbox")
	if _, err := fixture.store.ResolveNetwork(t.Context(), "sandbox"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("sandbox lookup after destroy = %v", err)
	}

	fixture.run(t, "stack", "down", "-f", stackPath)
	if machines, err := fixture.store.List(t.Context()); err != nil || len(machines) != 0 {
		t.Fatalf("machines after stack down = %#v, %v", machines, err)
	}
	if _, err := fixture.store.ResolveNetwork(t.Context(), "lab"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("lab lookup after stack down = %v", err)
	}
	if networks, err := fixture.store.ListNetworks(t.Context()); err != nil {
		t.Fatal(err)
	} else {
		for _, network := range networks {
			if network.Stack == "getting-started" {
				t.Fatalf("stack-owned network remains after stack down: %#v", network)
			}
		}
	}
	fixture.run(t, "image", "list")
	assertOutputContains(t, fixture.stdout.String(), "library/ubuntu-26.04-amd64", "library/nat", "library/dhcp")
}

func TestGettingStartedSecondNodeJoinsExistingStackNetworkWithDryClients(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	stackPath := testStackPath(t, "getting-started", "stack.yaml")
	prepareGettingStartedRoot(t, fixture)
	fixture.run(t, "stack", "up", "--build", "-f", stackPath)

	data, err := os.ReadFile(stackPath)
	if err != nil {
		t.Fatal(err)
	}
	exampleDir := filepath.Dir(stackPath)
	expanded := strings.ReplaceAll(string(data), "path: ../../../../library/nat", "path: "+filepath.Join(exampleDir, "../../../../library/nat"))
	expanded = strings.ReplaceAll(expanded, "path: ../../../../library/dhcp", "path: "+filepath.Join(exampleDir, "../../../../library/dhcp"))
	expanded += `
  ubuntu-2:
    image: library/ubuntu-26.04-amd64
    nics:
      - network: lab
    probes:
      readiness:
        provider: ssh
        timeout: 30s
        user: vm
        command:
          - sh
          - -c
          - "cloud-init status --wait >/dev/null && ip -4 -o address show scope global | grep -Fq ' inet 10.78.0.'"
    wait_ready: true
    ready_timeout: 10m
    depends_on: [dhcp]
`
	expandedPath := filepath.Join(t.TempDir(), "stack.yaml")
	if err := os.WriteFile(expandedPath, []byte(expanded), 0o600); err != nil {
		t.Fatal(err)
	}
	fixture.run(t, "stack", "validate", "-f", expandedPath)
	fixture.run(t, "stack", "up", "-f", expandedPath)
	assertGettingStartedStack(t, fixture, domain.MachineRunning, "nat", "dhcp", "ubuntu", "ubuntu-2")

	first, err := fixture.store.Resolve(t.Context(), "ubuntu")
	if err != nil {
		t.Fatal(err)
	}
	second, err := fixture.store.Resolve(t.Context(), "ubuntu-2")
	if err != nil {
		t.Fatal(err)
	}
	if len(first.NICs) != 1 || len(second.NICs) != 1 || first.NICs[0].NetworkID != second.NICs[0].NetworkID {
		t.Fatalf("Ubuntu network attachments differ: first = %#v, second = %#v", first.NICs, second.NICs)
	}
	fixture.run(t, "stack", "down", "-f", expandedPath)
}

func TestGettingStartedCrossHostCommandsUseDryClients(t *testing.T) {
	hostA, hostB := newDryToolFixture(t), newDryToolFixture(t)
	defer closeTestStore(t, hostA.store)
	defer closeTestStore(t, hostB.store)
	for _, fixture := range []*dryToolFixture{&hostA, &hostB} {
		fixture.cli.PairEndpointCheck = gettingStartedEndpointCheck{}
		fixture.pairs.EffectiveUID = func() int { return 0 }
	}

	gettingStarted := testStackPath(t, "getting-started", "stack.yaml")
	prepareGettingStartedRoot(t, hostA)
	hostA.run(t, "stack", "up", "--build", "-f", gettingStarted)
	hostA.run(t, "network", "list")
	assertOutputContains(t, hostA.stdout.String(), "lab")
	hostB.run(t, "network", "create", "lab")
	hostB.run(t, "network", "list")
	assertOutputContains(t, hostB.stdout.String(), "lab")
	pairGettingStartedNetworks(t, &hostA, &hostB, "lab", "192.0.2.10:51820")

	siteA := testStackPath(t, "cross-node-dhcp", "site-a.vm.yaml")
	siteB := testStackPath(t, "cross-node-dhcp", "site-b.vm.yaml")
	hostA.run(t, "stack", "up", "-f", siteA)
	hostB.run(t, "stack", "up", "-f", siteB)
	pairGettingStartedNetworks(t, &hostA, &hostB, "fabric", "192.0.2.10:51821")
	hostB.run(t, "shell", "l2-dhcp-client", "--", "ping", "-c", "3", "10.88.0.1")

	actions := hostB.ssh.Actions()
	if len(actions) == 0 {
		t.Fatal("cross-host guide recorded no SSH actions")
	}
	last := actions[len(actions)-1]
	if last.Operation != toolssh.OperationOpen || strings.Join(last.Request.Command, " ") != "ping -c 3 10.88.0.1" {
		t.Fatalf("cross-host ping action = %#v", last)
	}
	if countWireGuardActions(hostA.wireguard.Actions(), toolwireguard.OperationConfigure) < 2 ||
		countWireGuardActions(hostB.wireguard.Actions(), toolwireguard.OperationConfigure) < 2 {
		t.Fatalf("WireGuard actions: host A = %#v, host B = %#v", hostA.wireguard.Actions(), hostB.wireguard.Actions())
	}
}

func pairGettingStartedNetworks(t *testing.T, hostA, hostB *dryToolFixture, network, endpoint string) {
	t.Helper()
	offerOut, offerErr, code := hostA.invoke(t, "network", "pair", "offer", "--advertise", endpoint, network)
	if code != 0 || !strings.HasPrefix(strings.TrimSpace(offerOut), pairing.OfferPrefix) || !strings.Contains(offerErr, "Fingerprint:") {
		t.Fatalf("pair offer %s = code %d, stdout %q, stderr %q", network, code, offerOut, offerErr)
	}
	offer := strings.TrimSpace(offerOut)
	responseOut, responseErr, code := hostB.invoke(t,
		"network", "pair", "accept", "--yes", "--persistent-keepalive", "25s", network, offer,
	)
	if code != 0 || !strings.HasPrefix(strings.TrimSpace(responseOut), pairing.ResponsePrefix) || !strings.Contains(responseErr, "Configured network pair") {
		t.Fatalf("pair accept %s = code %d, stdout %q, stderr %q", network, code, responseOut, responseErr)
	}
	response := strings.TrimSpace(responseOut)
	completeOut, completeErr, code := hostA.invoke(t, "network", "pair", "complete", "--yes", network, response)
	if code != 0 || completeErr != "" || !strings.HasPrefix(completeOut, "configured ") {
		t.Fatalf("pair complete %s = code %d, stdout %q, stderr %q", network, code, completeOut, completeErr)
	}

	pair, err := hostA.store.NetworkPairForNetwork(t.Context(), mustNetwork(t, hostA, network).ID)
	if err != nil {
		t.Fatal(err)
	}
	hostA.run(t, "network", "pair", "reconcile", pair.ID)
	hostB.run(t, "network", "pair", "reconcile", pair.ID)
	hostA.run(t, "network", "pair", "list")
	assertOutputContains(t, hostA.stdout.String(), network, "configured", "ready")
	hostA.run(t, "network", "pair", "inspect", pair.ID)
	assertOutputContains(t, hostA.stdout.String(), pair.ID, `"runtime": "ready"`)
}

func mustNetwork(t *testing.T, fixture *dryToolFixture, name string) domain.Network {
	t.Helper()
	network, err := fixture.store.ResolveNetwork(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	return network
}

func assertGettingStartedStack(t *testing.T, fixture dryToolFixture, state domain.MachineState, names ...string) {
	t.Helper()
	for _, name := range names {
		machine, err := fixture.store.Resolve(t.Context(), name)
		if err != nil || machine.Stack != "getting-started" || machine.State != state {
			t.Fatalf("machine %s = %#v, %v; want stack getting-started state %s", name, machine, err, state)
		}
	}
	if network, err := fixture.store.ResolveNetwork(t.Context(), "lab"); err != nil || network.Stack != "getting-started" {
		t.Fatalf("lab network = %#v, %v", network, err)
	}
}

func assertGuideShellActions(t *testing.T, fixture dryToolFixture, shells []struct {
	machine string
	command []string
}) {
	t.Helper()
	actions := fixture.ssh.Actions()
	if len(actions) < len(shells) {
		t.Fatalf("SSH actions = %#v, want at least %d guide shells", actions, len(shells))
	}
	guideActions := actions[len(actions)-len(shells):]
	for index, shell := range shells {
		action := guideActions[index]
		if action.Operation != toolssh.OperationOpen || strings.Join(action.Request.Command, " ") != strings.Join(shell.command, " ") {
			t.Fatalf("guide shell %d = %#v, want machine %s command %q", index, action, shell.machine, strings.Join(shell.command, " "))
		}
		machine, err := fixture.store.Resolve(t.Context(), shell.machine)
		if err != nil {
			t.Fatal(err)
		}
		if action.Request.MachineID != machine.ID {
			t.Fatalf("guide shell %d targeted machine %q, want %s (%s)", index, action.Request.MachineID, shell.machine, machine.ID)
		}
	}
}

func countQEMUActions(actions []toolqemu.Action, operation toolqemu.Operation) int {
	count := 0
	for _, action := range actions {
		if action.Operation == operation {
			count++
		}
	}
	return count
}

func countWireGuardActions(actions []toolwireguard.Action, operation toolwireguard.Operation) int {
	count := 0
	for _, action := range actions {
		if action.Operation == operation {
			count++
		}
	}
	return count
}

func assertOutputContains(t *testing.T, output string, values ...string) {
	t.Helper()
	for _, value := range values {
		if !strings.Contains(output, value) {
			t.Fatalf("output is missing %q: %q", value, output)
		}
	}
}

func testStackPath(t *testing.T, elements ...string) string {
	t.Helper()
	path, err := filepath.Abs(filepath.Join(append([]string{"testdata"}, elements...)...))
	if err != nil {
		t.Fatal(err)
	}
	return path
}
