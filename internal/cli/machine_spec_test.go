package cli

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
	profileapi "github.com/awrenn/vm/pkg/profile"
)

func TestImperativeAndStackMachineResolutionAreEquivalent(t *testing.T) {
	resolver := profileResolverFixture(t)
	directory := t.TempDir()
	configPath := filepath.Join(directory, "vm.yaml")
	config := `name: parity
vms:
  declarative:
    profile: test/node
    cpus: 6
    memory_mib: 4096
    allow_egress: true
    nics:
      - network: default
`
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(filepath.Join(directory, "state"))
	c.Reconciler, c.Network = nil, nil
	c.Profiles = resolver
	c.Builder = fakeImageBuilder{image: domain.Image{
		Format: "qcow2", Arch: "x86_64", CPUs: 1, MemoryMiB: 512,
		BootOnceNetwork: true, SSHUser: "image-user",
	}}
	c.Disk = fakeDiskCloner{path: "/machines/node/disk.qcow2"}
	c.Backend = &fakeVMBackend{}
	if code := c.Run(t.Context(), []string{"profile", "build", resolver.definition.Name}); code != 0 {
		t.Fatalf("profile build code = %d, stderr = %q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := c.Run(t.Context(), []string{
		"run", "--name", "imperative", "--profile", resolver.definition.Name,
		"--cpus", "6", "--memory", "4096", "--allow-egress",
	}); code != 0 {
		t.Fatalf("imperative run code = %d, stderr = %q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := c.Run(t.Context(), []string{"stack", "up", "-f", configPath}); code != 0 {
		t.Fatalf("stack up code = %d, stderr = %q", code, stderr.String())
	}

	imperative, err := c.Store.Resolve(t.Context(), "imperative")
	if err != nil {
		t.Fatal(err)
	}
	declarative, err := c.Store.Resolve(t.Context(), "declarative")
	if err != nil {
		t.Fatal(err)
	}
	if got, want := comparableMachineSpec(imperative), comparableMachineSpec(declarative); !reflect.DeepEqual(got, want) {
		t.Fatalf("imperative and stack specs differ:\nimperative: %#v\nstack:      %#v", got, want)
	}
}

type comparableResolvedMachine struct {
	Image                   string
	BackingImageHash        string
	Arch                    string
	Profile                 string
	ProfileProtocol         int
	ProfileDefinitionDigest string
	MachineType             string
	CPUModel                string
	NICModel                string
	Firmware                string
	CPUs                    int
	MemoryMiB               int
	Networks                []string
	AllowEgress             bool
	Environment             map[string]string
	BootOnceNetwork         bool
	SSHUser                 string
	ImageProbes             *domain.ProbeRegistration
	ProbeOverride           *domain.ProbeOverride
	Probes                  *domain.ProbeRegistration
}

func comparableMachineSpec(machine domain.Machine) comparableResolvedMachine {
	networks := make([]string, len(machine.NICs))
	for index, nic := range machine.NICs {
		networks[index] = nic.NetworkName + "|" + nic.IP
	}
	return comparableResolvedMachine{
		Image: machine.Image, BackingImageHash: machine.BackingImageHash,
		Arch: machine.Arch, Profile: machine.Profile, ProfileProtocol: machine.ProfileProtocol,
		ProfileDefinitionDigest: machine.ProfileDefinitionDigest,
		MachineType:             machine.MachineType, CPUModel: machine.CPUModel,
		NICModel: machine.NICModel, Firmware: machine.Firmware,
		CPUs: machine.CPUs, MemoryMiB: machine.MemoryMiB, Networks: networks,
		AllowEgress: machine.AllowEgress, Environment: machine.Env,
		BootOnceNetwork: machine.BootOnceNetwork, SSHUser: machine.SSHUser,
		ImageProbes: machine.ImageProbes, ProbeOverride: machine.ProbeOverride, Probes: machine.Probes,
	}
}

func TestCreateResourceDiagnosticRemainsUsageError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Reconciler = nil
	if code := c.Run(t.Context(), []string{"create", "--name", "node", "--profile="}); code != 2 {
		t.Fatalf("create code = %d, stderr = %q", code, stderr.String())
	}
	want := "vm: machine resources are invalid\n" +
		"  machine: node\n" +
		"  resolved CPUs: 0\n" +
		"  resolved memory: 0 MiB\n" +
		"  expected: CPUs and memory greater than zero\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}

func TestRunResourceDiagnosticRemainsRuntimeError(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Reconciler = nil
	if err := c.Store.AddImage(t.Context(), domain.Image{
		ID: "11111111-1111-4111-8111-111111111111", Tag: "base",
		Arch: "x86_64", CPUs: 0, MemoryMiB: 512,
	}); err != nil {
		t.Fatal(err)
	}
	if code := c.Run(t.Context(), []string{"run", "--name", "node", "base"}); code != 1 {
		t.Fatalf("run code = %d, stderr = %q", code, stderr.String())
	}
	want := "vm: machine resources are invalid\n" +
		"  machine: node\n" +
		"  resolved CPUs: 0\n" +
		"  resolved memory: 512 MiB\n" +
		"  expected: CPUs and memory greater than zero\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}

func TestCreateReportsProfileNICMismatchBeforeReadingProbes(t *testing.T) {
	resolver := &staticProfileResolver{definition: profileapi.Definition{
		ProtocolVersion: 1, Suite: "test", LocalName: "router", Name: "test/router",
		Arch: "x86_64", CPUs: 1, MemoryMiB: 512,
		NICs: []profileapi.NIC{{Role: "service"}, {Role: "admin"}},
	}}
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Reconciler = nil
	c.Profiles = resolver
	missing := filepath.Join(t.TempDir(), "missing-probes.yaml")
	if code := c.Run(t.Context(), []string{"create", "--name", "router", "--profile", resolver.definition.Name, "--probes-file", missing}); code != 1 {
		t.Fatalf("create code = %d, stderr = %q", code, stderr.String())
	}
	want := "vm: network attachments do not satisfy the profile\n" +
		"  profile: test/router\n" +
		"  required NIC count: 2\n" +
		"  received NIC count: 1\n" +
		"  NIC roles: service, admin\n" +
		"  hint: provide networks in profile NIC role order; omit only trailing optional roles\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}

func TestStackDriftUsesCanonicalInheritedState(t *testing.T) {
	resolver := profileResolverFixture(t)
	directory := t.TempDir()
	configPath := filepath.Join(directory, "vm.yaml")
	config := `name: canonical-drift
vms:
  node:
    profile: test/node
    probes:
      readiness:
        provider: cloud-init
        success_marker: READY
        failure_marker: ERROR
`
	if err := os.WriteFile(configPath, []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}

	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(filepath.Join(directory, "state"))
	c.Reconciler, c.Network = nil, nil
	c.Profiles = resolver
	c.Builder = fakeImageBuilder{image: domain.Image{
		Format: "qcow2", Arch: "x86_64", CPUs: 1, MemoryMiB: 512,
	}}
	c.Disk = fakeDiskCloner{path: "/machines/node/disk.qcow2"}
	c.Backend = &fakeVMBackend{}
	if code := c.Run(t.Context(), []string{"profile", "build", resolver.definition.Name}); code != 0 {
		t.Fatalf("profile build code = %d, stderr = %q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := c.Run(t.Context(), []string{"stack", "up", "-f", configPath}); code != 0 {
		t.Fatalf("stack up code = %d, stderr = %q", code, stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	if code := c.Run(t.Context(), []string{"stack", "up", "-f", configPath}); code != 0 {
		t.Fatalf("idempotent stack up code = %d, stderr = %q", code, stderr.String())
	}
	if _, err := c.Store.Update(t.Context(), "node", func(machine *domain.Machine) error {
		machine.CPUs++
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := c.Run(t.Context(), []string{"stack", "up", "-f", configPath}); code != 1 ||
		!bytes.Contains(stderr.Bytes(), []byte("changed field: CPU count")) {
		t.Fatalf("CPU drift code/stderr = %d %q", code, stderr.String())
	}
	if _, err := c.Store.Update(t.Context(), "node", func(machine *domain.Machine) error {
		machine.CPUs = resolver.definition.CPUs
		machine.BackingImageHash = "sha256:stale"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stderr.Reset()
	if code := c.Run(t.Context(), []string{"stack", "up", "-f", configPath}); code != 1 ||
		!bytes.Contains(stderr.Bytes(), []byte("changed field: image")) {
		t.Fatalf("image drift code/stderr = %d %q", code, stderr.String())
	}
}
