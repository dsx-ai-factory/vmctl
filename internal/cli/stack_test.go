package cli

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	"github.com/awrenn/vm/internal/state"
)

func TestStackUpIsIdempotentAndDownRemovesOnlyOwnedResources(t *testing.T) {
	var stdout, stderr bytes.Buffer
	t.Setenv("VM_TEST_STACK_TOKEN", "secret-from-host")
	dir := t.TempDir()
	configPath := filepath.Join(dir, "vm.yaml")
	config := `name: demo
images:
  demo/base: {build: ./base}
networks:
  lab: {}
  data: {mtu: 1400}
vms:
  first:
    image: demo/base
    env:
      DHCP_CIDR: 10.0.0.0/8
      DEPLOY_TOKEN:
        valueFrom:
          env: VM_TEST_STACK_TOKEN
    allow_egress: true
    publish:
      - {host_port: 8888, guest_port: 80, protocol: tcp}
    nics:
      - {network: lab, mac: "02:00:00:00:00:11"}
      - {network: data}
    wait_ready: true
  second: {image: demo/base, network: lab, depends_on: [first]}
`
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(filepath.Join(dir, "base"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "base", "Image.pkr.hcl"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	builder := &countingImageBuilder{image: domain.Image{DiskPath: "/base", Format: "qcow2", Arch: "x86_64", CPUs: 2, MemoryMiB: 1024, BootOnceNetwork: true}}
	ready := &fakeReadyWaiter{}
	c := New(&stdout, &stderr)
	c.Store = state.New(filepath.Join(dir, "state"))
	c.Builder = builder
	c.Disk = fakeDiskCloner{path: "/machine/disk.qcow2"}
	vmBackend := &fakeVMBackend{}
	c.Backend = vmBackend
	c.Network = nil
	c.Ready = ready
	c.Reconciler = nil
	if err := c.Store.Add(domain.Machine{ID: "unrelated", Name: "unrelated", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if code := c.Run([]string{"stack", "up", "-f", configPath}); code != 0 {
			t.Fatalf("stack up attempt %d code = %d, stderr = %q", attempt+1, code, stderr.String())
		}
	}
	if builder.count != 1 {
		t.Fatalf("build count = %d, want 1", builder.count)
	}
	if len(ready.machines) != 2 {
		t.Fatalf("stack readiness waits = %d, want one per up", len(ready.machines))
	}
	for _, machine := range ready.machines {
		if machine.Name != "first" || !machine.BootOnceNetwork {
			t.Fatalf("stack readiness machine = %#v, want PXE metadata from built image", machine)
		}
	}
	for _, name := range []string{"first", "second"} {
		machine, err := c.Store.Resolve(name)
		if err != nil || machine.Stack != "demo" || machine.State != domain.MachineRunning {
			t.Fatalf("machine %s = %#v, %v", name, machine, err)
		}
		if name == "first" && (len(machine.NICs) != 2 || machine.NICs[0].MAC != "02:00:00:00:00:11" || machine.NICs[1].NetworkName != "data") {
			t.Fatalf("multi-NIC stack machine = %#v", machine.NICs)
		}
		if name == "first" && (machine.Env["DHCP_CIDR"] != "10.0.0.0/8" || machine.Env["DEPLOY_TOKEN"] != "secret-from-host" || machine.ConfigDrivePath == "") {
			t.Fatalf("guest environment = %#v, config drive = %q", machine.Env, machine.ConfigDrivePath)
		}
	}
	changedConfig := strings.Replace(config, "DHCP_CIDR: 10.0.0.0/8", "DHCP_CIDR: 10.1.0.0/16", 1)
	if err := os.WriteFile(configPath, []byte(changedConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := c.Run([]string{"stack", "up", "-f", configPath}); code != 1 || !strings.Contains(stderr.String(), "changed field: environment") {
		t.Fatalf("changed environment code/stderr = %d %q", code, stderr.String())
	}
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	if code := c.Run([]string{"destroy", "first"}); code != 1 {
		t.Fatalf("imperative destroy of stack VM code = %d, want 1", code)
	}
	if code := c.Run([]string{"network", "destroy", "lab"}); code != 1 {
		t.Fatalf("imperative destroy of stack network code = %d, want 1", code)
	}
	if code := c.Run([]string{"stack", "down", "-f", configPath}); code != 0 {
		t.Fatalf("stack down code = %d, stderr = %q", code, stderr.String())
	}
	if _, err := c.Store.Resolve("unrelated"); err != nil {
		t.Fatalf("stack down removed unrelated machine: %v", err)
	}
	if _, err := c.Store.Resolve("first"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("stack machine remains: %v", err)
	}
	if len(vmBackend.unpublished) != 0 {
		t.Fatalf("stack down tried live unpublish after stopping QEMU: %#v", vmBackend.unpublished)
	}
}

func TestStackUpResolvesEnvironmentBeforeMutation(t *testing.T) {
	const source = "VM_TEST_STACK_MISSING_INPUT"
	if err := os.Unsetenv(source); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	dir := t.TempDir()
	configPath := filepath.Join(dir, "vm.yaml")
	config := `name: missing-input
networks:
  lab: {}
vms:
  tower:
    image: demo/tower
    network: lab
    env:
      DEPLOY_TOKEN:
        valueFrom:
          env: VM_TEST_STACK_MISSING_INPUT
`
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	c := New(&stdout, &stderr)
	c.Store = state.New(filepath.Join(dir, "state"))
	c.Reconciler = nil
	if code := c.Run([]string{"stack", "validate", "-f", configPath}); code != 0 {
		t.Fatalf("validate code = %d, stderr = %q", code, stderr.String())
	}
	stderr.Reset()
	if code := c.Run([]string{"stack", "up", "-f", configPath}); code != 1 ||
		!strings.Contains(stderr.String(), "required environment variable is not set") ||
		!strings.Contains(stderr.String(), "expected host variable: VM_TEST_STACK_MISSING_INPUT") {
		t.Fatalf("stack up code/stderr = %d %q", code, stderr.String())
	}
	if networks, err := c.Store.ListNetworks(); err != nil || len(networks) != 0 {
		t.Fatalf("networks after missing input = %#v, %v", networks, err)
	}
	if machines, err := c.Store.List(); err != nil || len(machines) != 0 {
		t.Fatalf("machines after missing input = %#v, %v", machines, err)
	}
}

func TestStackValidateDoesNotReconcileRuntimeState(t *testing.T) {
	var stdout, stderr bytes.Buffer
	dir := t.TempDir()
	configPath := filepath.Join(dir, "vm.yaml")
	if err := os.WriteFile(configPath, []byte("name: demo\nvms:\n  node: {image: demo/base}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	reconciled := false
	c := New(&stdout, &stderr)
	c.Reconciler = runtimeReconcilerFunc(func(context.Context) error {
		reconciled = true
		return nil
	})
	if code := c.Run([]string{"stack", "validate", "-f", configPath}); code != 0 {
		t.Fatalf("validate code = %d, stderr = %q", code, stderr.String())
	}
	if reconciled {
		t.Fatal("stack validate reconciled runtime state")
	}
}

func TestStackListAliasAndUnknownCommandValidation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	dir := t.TempDir()
	configPath := filepath.Join(dir, "vm.yaml")
	if err := os.WriteFile(configPath, []byte("name: demo\nvms:\n  node: {image: demo/base}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := New(&stdout, &stderr)
	c.Store = state.New(filepath.Join(dir, "state"))
	c.Reconciler = nil
	if err := c.Store.Add(domain.Machine{ID: "node-id", Name: "node", Image: "demo/base", Stack: "demo", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}

	if code := c.Run([]string{"stack", "ls", "-f", configPath}); code != 0 {
		t.Fatalf("stack ls code = %d, stderr = %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "NAME") || !strings.Contains(stdout.String(), "node") {
		t.Fatalf("stack ls output = %q", stdout.String())
	}

	stdout.Reset()
	stderr.Reset()
	missing := filepath.Join(dir, "missing.yaml")
	if code := c.Run([]string{"stack", "frobnicate", "-f", missing}); code != 2 {
		t.Fatalf("unknown stack command code = %d, stderr = %q", code, stderr.String())
	}
	want := "vm: unknown stack command \"frobnicate\"\n" +
		"  expected: validate, config, build, up, ps, stop, or down\n" +
		"  hint: run 'vm help'\n"
	if stderr.String() != want {
		t.Fatalf("unknown stack command error = %q, want %q", stderr.String(), want)
	}
	if strings.Contains(stderr.String(), missing) {
		t.Fatalf("unknown command tried to load stack file: %q", stderr.String())
	}
}
