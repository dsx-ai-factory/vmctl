// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	qemubackend "github.com/awrenn/vm/internal/backend/qemu"
	vmbuild "github.com/awrenn/vm/internal/build"
	"github.com/awrenn/vm/internal/clients/ip/dryrun"
	toolpacker "github.com/awrenn/vm/internal/clients/packer"
	packerdry "github.com/awrenn/vm/internal/clients/packer/dryrun"
	toolqemu "github.com/awrenn/vm/internal/clients/qemu"
	qemudry "github.com/awrenn/vm/internal/clients/qemu/dryrun"
	toolqemuimg "github.com/awrenn/vm/internal/clients/qemuimg"
	qemuimgdry "github.com/awrenn/vm/internal/clients/qemuimg/dryrun"
	toolssh "github.com/awrenn/vm/internal/clients/ssh"
	sshdry "github.com/awrenn/vm/internal/clients/ssh/dryrun"
	wgdry "github.com/awrenn/vm/internal/clients/wireguard/dryrun"
	"github.com/awrenn/vm/internal/disk"
	"github.com/awrenn/vm/internal/domain"
	vmnetwork "github.com/awrenn/vm/internal/network"
	vmprobe "github.com/awrenn/vm/internal/probe"
	"github.com/awrenn/vm/internal/state"
)

type dryToolFixture struct {
	cli       *testCLI
	store     *state.Store
	stdout    *bytes.Buffer
	stderr    *bytes.Buffer
	packer    *packerdry.Client
	image     *qemuimgdry.Client
	qemu      *qemudry.Client
	ip        *dryrun.Client
	ssh       *sshdry.Client
	wireguard *wgdry.Client
	pairs     *vmnetwork.PairRuntime
	buildDir  string
}

func newDryToolFixture(t *testing.T) dryToolFixture {
	t.Helper()
	stateDir := t.TempDir()
	store := state.MustNew(stateDir)
	artifactPath := filepath.Join(t.TempDir(), "built.qcow2")
	if err := os.WriteFile(artifactPath, []byte("dry image artifact"), 0o600); err != nil {
		t.Fatal(err)
	}
	buildDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(buildDir, toolpacker.Entrypoint), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	packer := packerdry.New(toolpacker.Artifact{
		Source: filepath.Join(buildDir, toolpacker.ManifestName), DiskPath: artifactPath,
		Format: "qcow2", Architecture: "x86_64", CPUs: 2, MemoryMiB: 1024,
		SSHUser: "vm", HasProbes: true,
		ProbeRegistration: `{"version":1,"readiness":{"provider":"ssh","user":"vm","command":["true"]}}`,
	})
	image := qemuimgdry.New()
	image.SetInfo(artifactPath, toolqemuimg.Info{Format: "qcow2", VirtualSizeBytes: 8 << 30})
	qemu := qemudry.New(filepath.Join(stateDir, "runtime"))
	ip := dryrun.New()
	ssh := sshdry.New()
	wireguard := wgdry.New()
	services := vmnetwork.NewRuntimeServicesWithClients(store, ip, wireguard)
	stdout, stderr := &bytes.Buffer{}, &bytes.Buffer{}
	c := newTestCLI(stdout, stderr)
	c.Store = store
	c.Builder = vmbuild.NewPackerWithClients(packer, image)
	c.Disk = disk.NewCloner(image)
	qemuBackend := qemubackend.NewWithClient(qemu)
	c.Backend, c.Console = qemuBackend, qemuBackend
	c.Network, c.NetworkExports = services.Attachments, services.Exports
	c.PairRuntime = services.Pairs
	c.ShellSSH = ssh
	c.Probes = vmprobe.Runner{Providers: map[string]vmprobe.Provider{
		"ssh": vmprobe.SSHProvider{StateDir: store.Dir(), SSH: ssh},
	}}
	c.Reconciler = nil
	return dryToolFixture{
		cli: c, store: store, stdout: stdout, stderr: stderr,
		packer: packer, image: image, qemu: qemu, ip: ip, ssh: ssh,
		wireguard: wireguard, pairs: services.Pairs, buildDir: buildDir,
	}
}

func (f dryToolFixture) run(t *testing.T, arguments ...string) {
	t.Helper()
	stdout, stderr, code := f.invoke(t, arguments...)
	if code != 0 || !onlyWaitProgress(stderr) {
		t.Fatalf("vm %v = code %d, stdout %q, stderr %q", arguments, code, stdout, stderr)
	}
}

func onlyWaitProgress(output string) bool {
	if output == "" {
		return true
	}
	for _, line := range strings.Split(strings.TrimSuffix(output, "\n"), "\n") {
		if !strings.HasPrefix(line, "Waiting for vm ") ||
			(!strings.HasSuffix(line, " to be ready...") && !strings.HasSuffix(line, " to be healthy...")) {
			return false
		}
	}
	return true
}

func (f dryToolFixture) invoke(t *testing.T, arguments ...string) (string, string, int) {
	t.Helper()
	f.stdout.Reset()
	f.stderr.Reset()
	code := f.cli.Run(t.Context(), arguments)
	return f.stdout.String(), f.stderr.String(), code
}

func TestCLIDryToolSuiteBuildsRunsAndShellsThroughRealState(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	fixture.run(t, "build", "-t", "demo/base", fixture.buildDir)
	fixture.run(t, "run", "--name", "node", "demo/base")
	fixture.run(t, "shell", "node", "--", "test", "-f", "/run/ready")

	images, err := fixture.store.ListImages(t.Context())
	if err != nil || len(images) != 1 || images[0].Tag != "demo/base" || !images[0].Managed {
		t.Fatalf("images = %#v, %v", images, err)
	}
	machine, err := fixture.store.Resolve(t.Context(), "node")
	if err != nil || machine.State != domain.MachineRunning || machine.Runtime == nil {
		t.Fatalf("machine = %#v, %v", machine, err)
	}
	if actions := fixture.packer.Actions(); len(actions) != 1 || actions[0].Operation != toolpacker.OperationBuild {
		t.Fatalf("Packer actions = %#v", actions)
	}
	if actions := fixture.image.Actions(); countQEMUImageActions(actions, toolqemuimg.OperationInspect) != 1 || countQEMUImageActions(actions, toolqemuimg.OperationCreateOverlay) != 1 {
		t.Fatalf("qemu-img actions = %#v", actions)
	}
	if actions := fixture.qemu.Actions(); len(actions) == 0 || actions[0].Operation != toolqemu.OperationStart {
		t.Fatalf("QEMU actions = %#v", actions)
	}
	if actions := fixture.ssh.Actions(); len(actions) != 1 || actions[0].Operation != toolssh.OperationOpen || strings.Join(actions[0].Request.Command, " ") != "test -f /run/ready" {
		t.Fatalf("SSH actions = %#v", actions)
	}
	if len(fixture.ip.Actions()) == 0 {
		t.Fatal("IP client recorded no network effects")
	}
}

func countQEMUImageActions(actions []toolqemuimg.Action, operation toolqemuimg.Operation) int {
	count := 0
	for _, action := range actions {
		if action.Operation == operation {
			count++
		}
	}
	return count
}

func TestCLIDynamicNetworkAttachAndForcedDetachUseDryClients(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	fixture.run(t, "build", "-t", "demo/base", fixture.buildDir)
	fixture.run(t, "run", "--name", "node", "--max-nic-slots", "8", "demo/base")
	fixture.run(t, "network", "create", "data")
	fixture.run(t, "network", "attach", "--ip", "10.80.0.12/24", "data", "node")

	machine, err := fixture.store.Resolve(t.Context(), "node")
	if err != nil {
		t.Fatal(err)
	}
	if len(machine.NICs) != 2 || machine.NICs[1].NetworkName != "data" || machine.NICs[1].IP != "10.80.0.12/24" ||
		machine.Runtime == nil || len(machine.Runtime.NICs) != 2 || machine.Runtime.NICs[1].Phase != domain.RuntimeNICAttached {
		t.Fatalf("machine after live attach = %#v", machine)
	}
	if actions := fixture.qemu.Actions(); actions[len(actions)-1].Operation != toolqemu.OperationAttachNIC {
		t.Fatalf("QEMU actions after attach = %#v", actions)
	}

	stdout, stderr, code := fixture.invoke(t, "network", "detach", "data", "node")
	if code != 2 || stdout != "" || !strings.Contains(stderr, "running guest restart requires confirmation") || !strings.Contains(stderr, "--force") {
		t.Fatalf("non-interactive detach = code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	machine, err = fixture.store.Resolve(t.Context(), "node")
	if err != nil || len(machine.NICs) != 2 {
		t.Fatalf("machine after declined non-interactive detach = %#v, %v", machine, err)
	}

	fixture.run(t, "network", "detach", "--force", "data", "node")
	machine, err = fixture.store.Resolve(t.Context(), "node")
	if err != nil || machine.State != domain.MachineRunning || len(machine.NICs) != 1 || machine.NICs[0].NetworkName != "default" {
		t.Fatalf("machine after forced detach = %#v, %v", machine, err)
	}
	actions := fixture.qemu.Actions()
	if len(actions) < 2 || actions[len(actions)-2].Operation != toolqemu.OperationKill || actions[len(actions)-1].Operation != toolqemu.OperationStart {
		t.Fatalf("QEMU actions after forced detach = %#v", actions)
	}
}

func TestStackUpReconcilesNetworkMembershipWithDryClients(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	fixture.run(t, "build", "-t", "demo/base", fixture.buildDir)
	stackPath := filepath.Join(t.TempDir(), "vm.yaml")
	writeStack := func(data string) {
		t.Helper()
		if err := os.WriteFile(stackPath, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeStack(`name: demo
vms:
  node:
    image: demo/base
    nics: [{network: default}]
`)
	fixture.run(t, "stack", "up", "-f", stackPath)

	writeStack(`name: demo
networks:
  data: {}
vms:
  node:
    image: demo/base
    nics: [{network: default}, {network: data}]
`)
	fixture.run(t, "stack", "up", "-f", stackPath)
	machine, err := fixture.store.Resolve(t.Context(), "node")
	if err != nil || len(machine.NICs) != 2 || machine.NICs[1].NetworkName != "data" || machine.State != domain.MachineRunning {
		t.Fatalf("machine after stack live attach = %#v, %v", machine, err)
	}
	actions := fixture.qemu.Actions()
	if actions[len(actions)-1].Operation != toolqemu.OperationAttachNIC {
		t.Fatalf("QEMU actions after stack attach = %#v", actions)
	}

	writeStack(`name: demo
networks:
  data: {}
vms:
  node:
    image: demo/base
    nics: [{network: default}]
`)
	stdout, stderr, code := fixture.invoke(t, "stack", "up", "-f", stackPath)
	if code != 2 || stdout != "" || !strings.Contains(stderr, "stack network changes require guest restart confirmation") ||
		!strings.Contains(stderr, "guests requiring restart:\n    node") || !strings.Contains(stderr, "--force") {
		t.Fatalf("non-interactive stack removal = code %d, stdout %q, stderr %q", code, stdout, stderr)
	}
	machine, err = fixture.store.Resolve(t.Context(), "node")
	if err != nil || len(machine.NICs) != 2 {
		t.Fatalf("unauthorized stack removal changed machine = %#v, %v", machine, err)
	}

	fixture.run(t, "stack", "up", "--force", "-f", stackPath)
	machine, err = fixture.store.Resolve(t.Context(), "node")
	if err != nil || machine.State != domain.MachineRunning || len(machine.NICs) != 1 || machine.NICs[0].NetworkName != "default" {
		t.Fatalf("machine after forced stack removal = %#v, %v", machine, err)
	}
	actions = fixture.qemu.Actions()
	if len(actions) < 2 || actions[len(actions)-2].Operation != toolqemu.OperationKill || actions[len(actions)-1].Operation != toolqemu.OperationStart {
		t.Fatalf("QEMU actions after forced stack reconciliation = %#v", actions)
	}
}

func TestCLIPackerAmbiguousFailureLeavesNoCatalogEntryAndRetryConverges(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	cause := errors.New("simulated ambiguous Packer result")
	fixture.packer.AddFault(packerdry.Fault{Occurrence: 1, Point: packerdry.AfterEffect, Err: cause})
	if code := fixture.cli.Run(t.Context(), []string{"build", "-t", "demo/retry", fixture.buildDir}); code == 0 || !strings.Contains(fixture.stderr.String(), "image build failed") {
		t.Fatalf("failed build = code %d, stderr %q", code, fixture.stderr.String())
	}
	if images, err := fixture.store.ListImages(t.Context()); err != nil || len(images) != 0 {
		t.Fatalf("images after ambiguous failure = %#v, %v", images, err)
	}
	if _, ok := fixture.packer.Artifacts()[fixture.buildDir]; !ok {
		t.Fatalf("dry Packer did not retain ambiguous artifact: %#v", fixture.packer.Artifacts())
	}
	fixture.run(t, "build", "-t", "demo/retry", fixture.buildDir)
	if images, err := fixture.store.ListImages(t.Context()); err != nil || len(images) != 1 || images[0].Tag != "demo/retry" {
		t.Fatalf("images after retry = %#v, %v", images, err)
	}
}

func TestCLIQEMUImgPreEffectFailureLeavesNoMachineAndRetryConverges(t *testing.T) {
	fixture := newDryToolFixture(t)
	defer closeTestStore(t, fixture.store)
	fixture.run(t, "build", "-t", "demo/base", fixture.buildDir)
	cause := errors.New("simulated overlay failure")
	fixture.image.AddFault(qemuimgdry.Fault{Operation: toolqemuimg.OperationCreateOverlay, Occurrence: 1, Point: qemuimgdry.BeforeEffect, Err: cause})
	fixture.stdout.Reset()
	fixture.stderr.Reset()
	if code := fixture.cli.Run(t.Context(), []string{"create", "--name", "retry-node", "--image", "demo/base"}); code == 0 || !strings.Contains(fixture.stderr.String(), "machine disk overlay could not be created") {
		t.Fatalf("failed create = code %d, stderr %q", code, fixture.stderr.String())
	}
	if _, err := fixture.store.Resolve(t.Context(), "retry-node"); err == nil {
		t.Fatal("machine was registered after pre-effect disk failure")
	}
	fixture.run(t, "create", "--name", "retry-node", "--image", "demo/base")
	if machine, err := fixture.store.Resolve(t.Context(), "retry-node"); err != nil || machine.State != domain.MachineStopped {
		t.Fatalf("machine after retry = %#v, %v", machine, err)
	}
}
