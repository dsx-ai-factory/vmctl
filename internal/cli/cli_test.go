package cli

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identifier"
	vmnetwork "github.com/awrenn/vm/internal/network"
	vmprobe "github.com/awrenn/vm/internal/probe"
	"github.com/awrenn/vm/internal/state"
)

type recordingShellRunner struct {
	name string
	args []string
	err  error
}

func (r *recordingShellRunner) Run(name string, args []string, _ io.Reader, _, _ io.Writer) error {
	r.name, r.args = name, args
	return r.err
}

type fakeImageBuilder struct{ image domain.Image }

func (b fakeImageBuilder) Build(context.Context, string, map[string]string) (domain.Image, error) {
	if _, err := os.Stat(b.image.DiskPath); errors.Is(err, os.ErrNotExist) {
		file, createErr := os.CreateTemp("", "vm-test-image-")
		if createErr != nil {
			return domain.Image{}, createErr
		}
		if _, writeErr := file.WriteString("test image"); writeErr != nil {
			_ = file.Close()
			return domain.Image{}, writeErr
		}
		if closeErr := file.Close(); closeErr != nil {
			return domain.Image{}, closeErr
		}
		b.image.DiskPath = file.Name()
	}
	return b.image, nil
}

type countingImageBuilder struct {
	image domain.Image
	count int
}

func (b *countingImageBuilder) Build(context.Context, string, map[string]string) (domain.Image, error) {
	b.count++
	return fakeImageBuilder{image: b.image}.Build(context.Background(), "", nil)
}

type fakeDiskCloner struct{ path string }

func (d fakeDiskCloner) Clone(context.Context, domain.Image, string) (string, error) {
	return d.path, nil
}
func (d fakeDiskCloner) Copy(context.Context, string, string) (string, error) {
	return d.path, nil
}

type recordingDiskCloner struct {
	path         string
	images       []domain.Image
	destinations []string
}

func (d *recordingDiskCloner) Clone(_ context.Context, image domain.Image, destination string) (string, error) {
	d.images = append(d.images, image)
	d.destinations = append(d.destinations, destination)
	return d.path, nil
}

func (*recordingDiskCloner) Copy(context.Context, string, string) (string, error) {
	return "", errors.New("unexpected disk copy")
}

type fakeVMBackend struct {
	started     bool
	killed      []string
	published   []domain.PortPublication
	unpublished []domain.PortPublication
}

func (b *fakeVMBackend) Start(context.Context, domain.Machine, domain.NetworkAttachment) (*domain.Runtime, error) {
	b.started = true
	return &domain.Runtime{QMPPath: "/qmp"}, nil
}
func (*fakeVMBackend) Stop(context.Context, domain.Machine) error { return nil }
func (b *fakeVMBackend) Kill(_ context.Context, machine domain.Machine) error {
	b.killed = append(b.killed, machine.ID)
	return nil
}
func (*fakeVMBackend) Freeze(context.Context, domain.Machine) error   { return nil }
func (*fakeVMBackend) Unfreeze(context.Context, domain.Machine) error { return nil }
func (b *fakeVMBackend) Publish(_ context.Context, _ domain.Machine, publication domain.PortPublication) error {
	b.published = append(b.published, publication)
	return nil
}
func (b *fakeVMBackend) Unpublish(_ context.Context, _ domain.Machine, publication domain.PortPublication) error {
	b.unpublished = append(b.unpublished, publication)
	return nil
}

type fakeReadyWaiter struct {
	waited   bool
	machines []domain.Machine
}

func (w *fakeReadyWaiter) Wait(_ context.Context, machine domain.Machine) error {
	w.waited = true
	w.machines = append(w.machines, machine)
	return nil
}

type fakeProbeRunner struct {
	observation   domain.ProbeObservation
	checks, waits int
}

func (r *fakeProbeRunner) Check(_ context.Context, machine domain.Machine, kind string) domain.ProbeObservation {
	r.checks++
	result := r.observation
	result.Kind = kind
	if machine.Runtime != nil {
		result.BootID = machine.Runtime.BootID
	}
	result.ObservedAt = time.Now().UTC()
	return result
}
func (r *fakeProbeRunner) Wait(ctx context.Context, machine domain.Machine, kind string) (domain.ProbeObservation, error) {
	r.waits++
	return r.Check(ctx, machine, kind), nil
}

func TestHelp(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := New(&stdout, &stderr).Run([]string{"help"})
	if code != 0 {
		t.Fatalf("code = %d, want 0", code)
	}
	if !strings.Contains(stdout.String(), "vm manages local virtual machines") {
		t.Fatalf("help output missing synopsis: %q", stdout.String())
	}
	if !strings.Contains(stdout.String(), "--state-dir <path>") {
		t.Fatalf("help output missing state override: %q", stdout.String())
	}
	if stderr.Len() != 0 {
		t.Fatalf("unexpected stderr: %q", stderr.String())
	}
}

func TestShellRunsInlineCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	runner := &recordingShellRunner{}
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.ShellRunner = runner
	c.Reconciler = nil
	if err := c.Store.Add(domain.Machine{
		ID: "aa000000-0000-4000-8000-000000000000", Name: "node",
		State: domain.MachineRunning, VsockCID: 42, SSHUser: "ubuntu",
	}); err != nil {
		t.Fatal(err)
	}

	if code := c.Run([]string{"shell", "node", "--", "cat", "/proc/1/status"}); code != 0 {
		t.Fatalf("shell code = %d, stderr = %q", code, stderr.String())
	}
	if runner.name != "ssh" {
		t.Fatalf("runner name = %q, want ssh", runner.name)
	}
	if got, want := runner.args[len(runner.args)-1], "'cat' '/proc/1/status'"; got != want {
		t.Fatalf("remote command = %q, want %q", got, want)
	}

	runner.name, runner.args = "", nil
	stderr.Reset()
	if code := c.Run([]string{"shell", "node", "cat", "/proc/1/status"}); code != 2 {
		t.Fatalf("shell without separator code = %d, want 2", code)
	}
	if runner.name != "" {
		t.Fatal("shell without separator invoked SSH")
	}
	if !strings.Contains(stderr.String(), "vm shell <machine> [-- <command> [args...]]") {
		t.Fatalf("shell usage = %q", stderr.String())
	}
}

func TestShellReturnsRemoteCommandExitCode(t *testing.T) {
	var stdout, stderr bytes.Buffer
	command := exec.Command("sh", "-c", "exit 23")
	exitErr := command.Run()
	runner := &recordingShellRunner{err: exitErr}
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.ShellRunner = runner
	c.Reconciler = nil
	if err := c.Store.Add(domain.Machine{
		ID: "aa000000-0000-4000-8000-000000000000", Name: "node",
		State: domain.MachineRunning, VsockCID: 42, SSHUser: "ubuntu",
	}); err != nil {
		t.Fatal(err)
	}

	if code := c.Run([]string{"shell", "node", "--", "false"}); code != 23 {
		t.Fatalf("shell code = %d, want 23", code)
	}
}

func TestStateDirOverride(t *testing.T) {
	var stdout, stderr bytes.Buffer
	dir := filepath.Join(t.TempDir(), ".state")
	c := New(&stdout, &stderr)
	c.Reconciler = nil

	if code := c.Run([]string{"--state-dir", dir, "create", "--name", "node"}); code != 0 {
		t.Fatalf("create code = %d, stderr = %q", code, stderr.String())
	}
	if c.Store.Dir() != dir {
		t.Fatalf("store dir = %q, want %q", c.Store.Dir(), dir)
	}
	manager, ok := c.Network.(*vmnetwork.LinuxManager)
	if !ok {
		t.Fatalf("network manager type = %T", c.Network)
	}
	if manager.Store.Dir() != dir {
		t.Fatalf("network store dir = %q, want %q", manager.Store.Dir(), dir)
	}
	runner, ok := c.Probes.(vmprobe.Runner)
	if !ok {
		t.Fatalf("probe runner type = %T", c.Probes)
	}
	sshProvider, ok := runner.Providers["ssh"].(vmprobe.SSHProvider)
	if !ok {
		t.Fatalf("SSH probe provider type = %T", runner.Providers["ssh"])
	}
	if sshProvider.StateDir != dir {
		t.Fatalf("SSH probe state dir = %q, want %q", sshProvider.StateDir, dir)
	}
	if _, err := state.New(dir).Resolve("node"); err != nil {
		t.Fatalf("resolve node from overridden state: %v", err)
	}
}

func TestStateDirOverrideRequiresPath(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := New(&stdout, &stderr).Run([]string{"--state-dir"}); code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
	want := "vm: state directory path is required\n" +
		"  option: --state-dir\n" +
		"  expected: a path after '--state-dir'\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}

func TestCommandIsRequired(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := New(&stdout, &stderr).Run(nil); code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
	want := "vm: command required\n" +
		"  usage: vm [--state-dir <path>] <command> [options]\n" +
		"  hint: run 'vm help' to see available commands\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}

func TestRelativeStateDirIsCanonicalized(t *testing.T) {
	root := t.TempDir()
	t.Chdir(root)
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Reconciler = nil
	if code := c.Run([]string{"--state-dir", ".state", "create", "--name", "node"}); code != 0 {
		t.Fatalf("create code = %d, stderr = %q", code, stderr.String())
	}
	want := filepath.Join(root, ".state")
	if c.Store.Dir() != want {
		t.Fatalf("store dir = %q, want %q", c.Store.Dir(), want)
	}
	runner := c.Probes.(vmprobe.Runner)
	provider := runner.Providers["ssh"].(vmprobe.SSHProvider)
	if provider.StateDir != want {
		t.Fatalf("SSH probe state dir = %q, want %q", provider.StateDir, want)
	}
}

func TestProjectConfigStateDir(t *testing.T) {
	project := t.TempDir()
	child := filepath.Join(project, "services", "api")
	if err := os.MkdirAll(child, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(project, ".vm.cfg"), []byte("state-dir: .state\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(child)

	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Reconciler = nil
	if code := c.Run([]string{"create", "--name", "project-node"}); code != 0 {
		t.Fatalf("create code = %d, stderr = %q", code, stderr.String())
	}
	want := filepath.Join(project, ".state")
	if c.Store.Dir() != want {
		t.Fatalf("store dir = %q, want %q", c.Store.Dir(), want)
	}
	if _, err := state.New(want).Resolve("project-node"); err != nil {
		t.Fatalf("resolve node from project state: %v", err)
	}
}

func TestStateDirFlagOverridesProjectConfig(t *testing.T) {
	project := t.TempDir()
	if err := os.WriteFile(filepath.Join(project, ".vm.cfg"), []byte("state-dir: config-state\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Chdir(project)
	override := filepath.Join(project, "flag-state")

	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Reconciler = nil
	if code := c.Run([]string{"--state-dir", override, "create", "--name", "flag-node"}); code != 0 {
		t.Fatalf("create code = %d, stderr = %q", code, stderr.String())
	}
	if c.Store.Dir() != override {
		t.Fatalf("store dir = %q, want flag override %q", c.Store.Dir(), override)
	}
	if _, err := os.Stat(filepath.Join(project, "config-state")); !os.IsNotExist(err) {
		t.Fatalf("config state directory unexpectedly used: %v", err)
	}
}

func TestMachineCatalogCommands(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())

	if code := c.Run([]string{"create", "--name", "node", "--cpus", "4"}); code != 0 {
		t.Fatalf("create code = %d, stderr = %q", code, stderr.String())
	}
	id := strings.TrimSpace(stdout.String())
	if len(id) != 36 {
		t.Fatalf("create ID = %q", id)
	}
	machineDir := filepath.Join(c.Store.Dir(), "machines", id)
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machineDir, "disk.qcow2"), []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	if code := c.Run([]string{"clone", id[:8], "--name", "copy"}); code != 0 {
		t.Fatalf("clone code = %d, stderr = %q", code, stderr.String())
	}

	stdout.Reset()
	if code := c.Run([]string{"list"}); code != 0 {
		t.Fatalf("list code = %d, stderr = %q", code, stderr.String())
	}
	if output := stdout.String(); !strings.Contains(output, "node") || !strings.Contains(output, "copy") {
		t.Fatalf("list output missing machines: %q", output)
	}

	stdout.Reset()
	if code := c.Run([]string{"destroy", "copy"}); code != 0 {
		t.Fatalf("destroy code = %d, stderr = %q", code, stderr.String())
	}
	stdout.Reset()
	if code := c.Run([]string{"destroy", "node"}); code != 0 {
		t.Fatalf("destroy source code = %d, stderr = %q", code, stderr.String())
	}
	if _, err := os.Stat(machineDir); !os.IsNotExist(err) {
		t.Fatalf("machine directory still exists: %v", err)
	}
}

func TestCreateFromRegisteredImageClonesWritableDisk(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Reconciler = nil
	image := domain.Image{
		ID: "11111111-1111-4111-8111-111111111111", Tag: "ubuntu",
		DiskPath: "/images/ubuntu.qcow2", Format: "qcow2", BootOnceNetwork: true,
	}
	if err := c.Store.AddImage(image); err != nil {
		t.Fatal(err)
	}
	cloner := &recordingDiskCloner{path: "/machines/node/disk.qcow2"}
	c.Disk = cloner

	if code := c.Run([]string{"create", "--name", "node", "--image", image.Tag}); code != 0 {
		t.Fatalf("create code = %d, stderr = %q", code, stderr.String())
	}
	machine, err := c.Store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	if machine.Image != image.Tag || machine.DiskPath != cloner.path || !machine.BootOnceNetwork {
		t.Fatalf("created machine did not retain cloned image state: %#v", machine)
	}
	if len(cloner.images) != 1 || cloner.images[0].ID != image.ID {
		t.Fatalf("cloned images = %#v, want registered image %q", cloner.images, image.ID)
	}
	wantDestination := filepath.Join(c.Store.Dir(), "machines", machine.ID)
	if len(cloner.destinations) != 1 || cloner.destinations[0] != wantDestination {
		t.Fatalf("clone destinations = %#v, want %q", cloner.destinations, wantDestination)
	}
}

func TestQuietListFeedsMultiMachineDestroy(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	for _, name := range []string{"one", "two", "three"} {
		if code := c.Run([]string{"create", "--name", name}); code != 0 {
			t.Fatalf("create %s code = %d, stderr = %q", name, code, stderr.String())
		}
	}

	stdout.Reset()
	if code := c.Run([]string{"ls", "-q"}); code != 0 {
		t.Fatalf("ls -q code = %d, stderr = %q", code, stderr.String())
	}
	ids := strings.Fields(stdout.String())
	if len(ids) != 3 {
		t.Fatalf("ls -q returned %d IDs, want 3: %q", len(ids), stdout.String())
	}
	for _, id := range ids {
		if len(id) != 36 {
			t.Fatalf("ls -q returned non-canonical ID %q", id)
		}
	}

	stdout.Reset()
	destroyArgs := append([]string{"destroy"}, ids...)
	if code := c.Run(destroyArgs); code != 0 {
		t.Fatalf("destroy $(vm ls -q) code = %d, stderr = %q", code, stderr.String())
	}
	machines, err := c.Store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(machines) != 0 {
		t.Fatalf("machines remain after destroy: %#v", machines)
	}
}

func TestForceDestroyKillsRunningAndFrozenMachines(t *testing.T) {
	var stdout, stderr bytes.Buffer
	backend := &fakeVMBackend{}
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Backend = backend
	c.Network = nil
	c.Reconciler = nil
	for _, machine := range []domain.Machine{
		{ID: "aa000000-0000-4000-8000-000000000000", Name: "running", State: domain.MachineRunning, Runtime: &domain.Runtime{QMPPath: "/running"}},
		{ID: "bb000000-0000-4000-8000-000000000000", Name: "frozen", State: domain.MachineFrozen, Runtime: &domain.Runtime{QMPPath: "/frozen"}},
		{ID: "cc000000-0000-4000-8000-000000000000", Name: "stopped", State: domain.MachineStopped},
	} {
		if err := c.Store.Add(machine); err != nil {
			t.Fatal(err)
		}
	}
	if code := c.Run([]string{"destroy", "-f", "running", "frozen", "stopped"}); code != 0 {
		t.Fatalf("destroy -f code = %d, stderr = %q", code, stderr.String())
	}
	if got, want := strings.Join(backend.killed, ","), "aa000000-0000-4000-8000-000000000000,bb000000-0000-4000-8000-000000000000"; got != want {
		t.Fatalf("killed IDs = %q, want %q", got, want)
	}
	machines, err := c.Store.List()
	if err != nil {
		t.Fatal(err)
	}
	if len(machines) != 0 {
		t.Fatalf("machines remain after destroy -f: %#v", machines)
	}
}

func TestDestroyWithoutForceRefusesRunningMachine(t *testing.T) {
	var stdout, stderr bytes.Buffer
	backend := &fakeVMBackend{}
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Backend = backend
	c.Network = nil
	c.Reconciler = nil
	if err := c.Store.Add(domain.Machine{ID: "id", Name: "running", State: domain.MachineRunning, Runtime: &domain.Runtime{QMPPath: "/qmp"}}); err != nil {
		t.Fatal(err)
	}
	if code := c.Run([]string{"destroy", "running"}); code != 1 {
		t.Fatalf("destroy code = %d, want 1", code)
	}
	if len(backend.killed) != 0 {
		t.Fatalf("destroy without -f killed machine: %#v", backend.killed)
	}
}

func TestPublishListUnpublishAndForceDestroy(t *testing.T) {
	var stdout, stderr bytes.Buffer
	vmBackend := &fakeVMBackend{}
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Backend = vmBackend
	c.Network = nil
	c.Reconciler = nil
	machine := domain.Machine{
		ID: "aa000000-0000-4000-8000-000000000000", Name: "web", AllowEgress: true,
		State: domain.MachineRunning, Runtime: &domain.Runtime{QMPPath: "/qmp"},
	}
	if err := c.Store.Add(machine); err != nil {
		t.Fatal(err)
	}
	if code := c.Run([]string{"publish", "8888:web:80"}); code != 0 {
		t.Fatalf("publish code = %d, stderr = %q", code, stderr.String())
	}
	stored, err := c.Store.Resolve("web")
	if err != nil || len(stored.Publications) != 1 || stored.Publications[0].ListenAddress != "127.0.0.1" {
		t.Fatalf("stored publication = %#v, %v", stored.Publications, err)
	}
	stdout.Reset()
	if code := c.Run([]string{"publish", "list", "web"}); code != 0 || !strings.Contains(stdout.String(), "127.0.0.1:8888") {
		t.Fatalf("publish list code/output = %d %q", code, stdout.String())
	}
	if code := c.Run([]string{"destroy", "web"}); code != 1 || !strings.Contains(stderr.String(), "published ports") {
		t.Fatalf("ordinary destroy code/stderr = %d %q", code, stderr.String())
	}
	if code := c.Run([]string{"destroy", "-f", "web"}); code != 0 {
		t.Fatalf("destroy -f code = %d, stderr = %q", code, stderr.String())
	}
	if len(vmBackend.published) != 1 || len(vmBackend.unpublished) != 1 || len(vmBackend.killed) != 1 {
		t.Fatalf("backend calls = publish %#v unpublish %#v kill %#v", vmBackend.published, vmBackend.unpublished, vmBackend.killed)
	}
}

func TestAmbiguousTargetListsMatches(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "aa000000-0000-4000-8000-000000000000", Name: "one"},
		{ID: "ab000000-0000-4000-8000-000000000000", Name: "two"},
	} {
		if err := c.Store.Add(machine); err != nil {
			t.Fatal(err)
		}
	}
	if code := c.Run([]string{"destroy", "a"}); code != 1 {
		t.Fatalf("destroy code = %d, want 1", code)
	}
	for _, want := range []string{"aa000000", "one", "ab000000", "two"} {
		if !strings.Contains(stderr.String(), want) {
			t.Fatalf("ambiguous error missing %q: %q", want, stderr.String())
		}
	}
}

func TestNetworkCatalogCommands(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())

	if code := c.Run([]string{"network", "create", "--mtu", "9000", "cluster"}); code != 0 {
		t.Fatalf("network create code = %d, stderr = %q", code, stderr.String())
	}
	stdout.Reset()
	if code := c.Run([]string{"network", "list"}); code != 0 {
		t.Fatalf("network list code = %d, stderr = %q", code, stderr.String())
	}
	for _, want := range []string{"default", "1500", "cluster", "9000"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("network list missing %q: %q", want, stdout.String())
		}
	}
}

func TestBuildImagesAndRun(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Builder = fakeImageBuilder{image: domain.Image{DiskPath: "/images/base.qcow2", Format: "qcow2", Arch: "x86_64", CPUs: 2, MemoryMiB: 1024}}
	c.Disk = fakeDiskCloner{path: "/machines/node/disk.qcow2"}
	backend := &fakeVMBackend{}
	c.Backend = backend
	c.Network = nil
	ready := &fakeReadyWaiter{}
	c.Ready = ready

	if code := c.Run([]string{"build", "-t", "demo/base", "."}); code != 0 {
		t.Fatalf("build code = %d, stderr = %q", code, stderr.String())
	}
	stdout.Reset()
	if code := c.Run([]string{"images"}); code != 0 || !strings.Contains(stdout.String(), "demo/base") {
		t.Fatalf("images code/output = %d, %q, stderr = %q", code, stdout.String(), stderr.String())
	}
	stdout.Reset()
	if code := c.Run([]string{"run", "--name", "node", "--wait-ready", "demo/base"}); code != 0 {
		t.Fatalf("run code = %d, stderr = %q", code, stderr.String())
	}
	if !backend.started {
		t.Fatal("run did not start backend")
	}
	if !ready.waited {
		t.Fatal("run --wait-ready did not wait for guest readiness")
	}
	machine, err := c.Store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	if machine.State != domain.MachineRunning || machine.DiskPath != "/machines/node/disk.qcow2" || len(machine.NICs) != 1 || machine.NICs[0].NetworkName != "default" {
		t.Fatalf("unexpected machine: %#v", machine)
	}
}

func TestImageCatalogListDeleteAndPrune(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	now := time.Now()
	artifactDir := t.TempDir()
	images := []domain.Image{
		{ID: "aa000000-0000-4000-8000-000000000000", Tag: "used", DiskPath: filepath.Join(artifactDir, "used.qcow2"), CreatedAt: now},
		{ID: "bb000000-0000-4000-8000-000000000000", Tag: "unused", DiskPath: filepath.Join(artifactDir, "unused.qcow2"), CreatedAt: now.Add(time.Second)},
		{ID: "cc000000-0000-4000-8000-000000000000", Tag: "delete-me", DiskPath: filepath.Join(artifactDir, "delete.qcow2"), CreatedAt: now.Add(2 * time.Second)},
	}
	for _, image := range images {
		if err := os.WriteFile(image.DiskPath, []byte(image.Tag), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := c.Store.AddImage(image); err != nil {
			t.Fatal(err)
		}
	}
	if err := c.Store.Add(domain.Machine{ID: "machine-id", Name: "node", Image: "used", State: domain.MachineStopped, CreatedAt: now}); err != nil {
		t.Fatal(err)
	}

	if code := c.Run([]string{"images", "ls", "-q"}); code != 0 {
		t.Fatalf("images ls -q code = %d, stderr = %q", code, stderr.String())
	}
	ids := strings.Fields(stdout.String())
	if len(ids) != 3 {
		t.Fatalf("images ls -q returned %d IDs: %q", len(ids), stdout.String())
	}
	for _, id := range ids {
		if len(id) != 71 {
			t.Fatalf("images ls -q returned non-canonical hash %q", id)
		}
	}

	stdout.Reset()
	deleteImage, err := c.Store.ResolveImage(images[2].Tag)
	if err != nil {
		t.Fatal(err)
	}
	if code := c.Run([]string{"images", "delete", images[2].Tag}); code != 0 {
		t.Fatalf("images delete code = %d, stderr = %q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != deleteImage.Hash {
		t.Fatalf("images delete output = %q, want %q", got, deleteImage.Hash)
	}
	if _, err := os.Stat(images[2].DiskPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("deleted image artifact stat error = %v, want not exist", err)
	}

	stdout.Reset()
	if code := c.Run([]string{"images", "prune"}); code != 0 {
		t.Fatalf("images prune code = %d, stderr = %q", code, stderr.String())
	}
	if got := strings.TrimSpace(stdout.String()); got != "" {
		t.Fatalf("images prune output = %q, want empty", got)
	}
	if _, err := os.Stat(images[1].DiskPath); err != nil {
		t.Fatalf("current unused image artifact was removed: %v", err)
	}
	if _, err := os.Stat(images[0].DiskPath); err != nil {
		t.Fatalf("used image artifact was removed: %v", err)
	}
	remaining, err := c.Store.ListImages()
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 2 {
		t.Fatalf("remaining images = %#v, want used and unused", remaining)
	}
}

func TestImageDeleteRetainsSharedArtifactUntilLastRegistration(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	artifact := filepath.Join(t.TempDir(), "shared.qcow2")
	if err := os.WriteFile(artifact, []byte("disk"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, image := range []domain.Image{
		{ID: "aa000000-0000-4000-8000-000000000000", Tag: "one", DiskPath: artifact},
		{ID: "bb000000-0000-4000-8000-000000000000", Tag: "two", DiskPath: artifact},
	} {
		if err := c.Store.AddImage(image); err != nil {
			t.Fatal(err)
		}
	}
	if code := c.Run([]string{"images", "delete", "one"}); code != 0 {
		t.Fatalf("delete first shared image code = %d, stderr = %q", code, stderr.String())
	}
	if _, err := os.Stat(artifact); err != nil {
		t.Fatalf("shared artifact removed with a registration remaining: %v", err)
	}
	stdout.Reset()
	if code := c.Run([]string{"images", "delete", "two"}); code != 0 {
		t.Fatalf("delete last shared image code = %d, stderr = %q", code, stderr.String())
	}
	if _, err := os.Stat(artifact); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("shared artifact stat error = %v, want not exist", err)
	}
}

func TestImageQuietListFeedsBulkDelete(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	for index, image := range []domain.Image{
		{ID: "aa000000-0000-4000-8000-000000000000", Tag: "one"},
		{ID: "bb000000-0000-4000-8000-000000000000", Tag: "two"},
	} {
		image.CreatedAt = time.Now().Add(time.Duration(index) * time.Second)
		if err := c.Store.AddImage(image); err != nil {
			t.Fatal(err)
		}
	}
	if code := c.Run([]string{"images", "list", "-q"}); code != 0 {
		t.Fatalf("images list -q code = %d, stderr = %q", code, stderr.String())
	}
	deleteArgs := append([]string{"images", "rm"}, strings.Fields(stdout.String())...)
	stdout.Reset()
	if code := c.Run(deleteArgs); code != 0 {
		t.Fatalf("images rm $(images list -q) code = %d, stderr = %q", code, stderr.String())
	}
	remaining, err := c.Store.ListImages()
	if err != nil {
		t.Fatal(err)
	}
	if len(remaining) != 0 {
		t.Fatalf("images remain after bulk delete: %#v", remaining)
	}
}

func TestImageDeleteRefusesDependentsAndForceDestroysMachinesAndOverlays(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Reconciler = nil
	c.Network = nil
	backend := &fakeVMBackend{}
	c.Backend = backend
	artifact := filepath.Join(t.TempDir(), "base.qcow2")
	if err := os.WriteFile(artifact, []byte("base"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.AddImage(domain.Image{
		ID: "44444444-4444-4444-8444-444444444444", Tag: "base",
		DiskPath: artifact, Format: "qcow2", CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}
	machineID := "55555555-5555-4555-8555-555555555555"
	machineDir := filepath.Join(c.Store.Dir(), "machines", machineID)
	if err := os.MkdirAll(machineDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(machineDir, "disk.qcow2"), []byte("overlay"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := c.Store.Add(domain.Machine{
		ID: machineID, Name: "node", Image: "base", DiskPath: filepath.Join(machineDir, "disk.qcow2"),
		State: domain.MachineRunning, Runtime: &domain.Runtime{QMPPath: "/qmp"}, CreatedAt: time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	if code := c.Run([]string{"images", "delete", "base"}); code != 1 {
		t.Fatalf("non-force delete code = %d, stderr = %q", code, stderr.String())
	}
	if _, err := c.Store.Resolve("node"); err != nil {
		t.Fatalf("non-force delete removed machine: %v", err)
	}
	if _, err := os.Stat(artifact); err != nil {
		t.Fatalf("non-force delete removed artifact: %v", err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := c.Run([]string{"images", "delete", "--force", "base"}); code != 0 {
		t.Fatalf("force delete code = %d, stderr = %q", code, stderr.String())
	}
	if len(backend.killed) != 1 || backend.killed[0] != machineID {
		t.Fatalf("force delete killed = %#v", backend.killed)
	}
	if _, err := c.Store.Resolve("node"); !errors.Is(err, identifier.ErrNotFound) {
		t.Fatalf("force delete machine resolve error = %v", err)
	}
	if _, err := os.Stat(machineDir); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("force delete machine storage stat error = %v", err)
	}
	if _, err := os.Stat(artifact); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("force delete artifact stat error = %v", err)
	}
	if images, err := c.Store.ListImages(); err != nil || len(images) != 0 {
		t.Fatalf("force delete images = %#v, %v", images, err)
	}
}

func TestRunWaitReadyRequiresResolvedProbeBeforeLaunch(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Builder = fakeImageBuilder{image: domain.Image{DiskPath: "/images/base.qcow2", Arch: "x86_64", CPUs: 1, MemoryMiB: 512}}
	backend := &fakeVMBackend{}
	c.Backend, c.Network, c.Reconciler = backend, nil, nil
	if code := c.Run([]string{"build", "-t", "demo/base", "."}); code != 0 {
		t.Fatalf("build = %d: %s", code, stderr.String())
	}
	stdout.Reset()
	if code := c.Run([]string{"run", "--name", "node", "--wait-ready", "demo/base"}); code != 1 {
		t.Fatalf("run = %d, stderr = %q", code, stderr.String())
	}
	if backend.started {
		t.Fatal("backend started without a readiness probe")
	}
}

func TestRunCopiesProbeRegistrationAndHealthCachesObservation(t *testing.T) {
	var stdout, stderr bytes.Buffer
	health := &domain.ProbeSpec{Provider: "http", Transport: "vsock", Port: 8080, Path: "/healthz", Method: "GET", SuccessStatuses: []int{200}, Timeout: domain.ProbeDuration(time.Second), Interval: domain.ProbeDuration(time.Millisecond), Attempts: 1}
	ready := &domain.ProbeSpec{Provider: "ssh", Timeout: domain.ProbeDuration(time.Second), Interval: domain.ProbeDuration(time.Millisecond), Attempts: 1}
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Builder = fakeImageBuilder{image: domain.Image{DiskPath: "/images/base.qcow2", Arch: "x86_64", CPUs: 1, MemoryMiB: 512, Probes: &domain.ProbeRegistration{Version: 1, Readiness: ready, Health: health}}}
	c.Disk = fakeDiskCloner{path: "/machines/node/disk.qcow2"}
	backend := &fakeVMBackend{}
	c.Backend, c.Network, c.Reconciler = backend, nil, nil
	probes := &fakeProbeRunner{observation: domain.ProbeObservation{Status: domain.ProbeHealthy, Detail: "HTTP 200"}}
	c.Probes = probes
	if code := c.Run([]string{"build", "-t", "demo/base", "."}); code != 0 {
		t.Fatalf("build = %d: %s", code, stderr.String())
	}
	stdout.Reset()
	if code := c.Run([]string{"run", "--name", "node", "--wait-ready", "demo/base"}); code != 0 {
		t.Fatalf("run = %d: %s", code, stderr.String())
	}
	stdout.Reset()
	if code := c.Run([]string{"health", "-q", "node"}); code != 0 {
		t.Fatalf("health = %d: %s", code, stderr.String())
	}
	if stdout.String() != "node\thealthy\n" {
		t.Fatalf("quiet health = %q", stdout.String())
	}
	machine, err := c.Store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	if machine.Probes == nil || machine.Probes.Health.Port != 8080 || machine.HealthObservation == nil {
		t.Fatalf("machine = %#v", machine)
	}
	if probes.waits != 1 || probes.checks != 2 {
		t.Fatalf("runner waits/checks = %d/%d", probes.waits, probes.checks)
	}
	stdout.Reset()
	if code := c.Run([]string{"inspect", "node"}); code != 0 || !strings.Contains(stdout.String(), `"health_observation"`) {
		t.Fatalf("inspect = %d, %q", code, stdout.String())
	}
}

func TestHealthDistinguishesStoppedAndUnknown(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Reconciler = nil
	for _, machine := range []domain.Machine{
		{ID: "stopped", Name: "stopped", State: domain.MachineStopped},
		{ID: "unknown", Name: "unknown", State: domain.MachineRunning, Runtime: &domain.Runtime{}},
	} {
		if err := c.Store.Add(machine); err != nil {
			t.Fatal(err)
		}
	}
	if code := c.Run([]string{"health", "-q", "stopped", "unknown"}); code != 1 {
		t.Fatalf("health = %d", code)
	}
	if output := stdout.String(); !strings.Contains(output, "stopped\tstopped") || !strings.Contains(output, "unknown\tunknown") {
		t.Fatalf("output = %q", output)
	}
}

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

func TestRunAcceptsDeterministicMAC(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Builder = fakeImageBuilder{image: domain.Image{DiskPath: "/images/base.qcow2", Format: "qcow2", Arch: "x86_64", CPUs: 1, MemoryMiB: 512}}
	c.Disk = fakeDiskCloner{path: "/machines/node/disk.qcow2"}
	c.Backend = &fakeVMBackend{}
	c.Network = nil
	if code := c.Run([]string{"build", "-t", "demo/base", "."}); code != 0 {
		t.Fatalf("build code = %d, stderr = %q", code, stderr.String())
	}
	stdout.Reset()
	if code := c.Run([]string{"run", "--name", "node", "--mac", "02-00-00-00-00-21", "demo/base"}); code != 0 {
		t.Fatalf("run code = %d, stderr = %q", code, stderr.String())
	}
	machine, err := c.Store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	if len(machine.NICs) != 1 || machine.NICs[0].MAC != "02:00:00:00:00:21" {
		t.Fatalf("NICs = %#v, want normalized override", machine.NICs)
	}
}

func TestCreateRejectsInvalidOrDuplicateMAC(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	if code := c.Run([]string{"create", "--name", "bad", "--mac", "not-a-mac"}); code != 1 {
		t.Fatalf("invalid MAC code = %d, want 1", code)
	}
	stderr.Reset()
	if code := c.Run([]string{"create", "--name", "one", "--mac", "02:00:00:00:00:21"}); code != 0 {
		t.Fatalf("first create code = %d, stderr = %q", code, stderr.String())
	}
	if code := c.Run([]string{"create", "--name", "two", "--mac", "02:00:00:00:00:21"}); code != 1 {
		t.Fatalf("duplicate MAC code = %d, want 1", code)
	}
}

func TestCreatePersistsOrderedNICsWithOptionalMACs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	for _, network := range []domain.Network{
		{ID: "admin-id", Name: "admin", Bridge: "vmbadmin", MTU: 1500},
		{ID: "data-id", Name: "data", Bridge: "vmbdata", MTU: 1400},
	} {
		if err := c.Store.AddNetwork(network); err != nil {
			t.Fatal(err)
		}
	}
	code := c.Run([]string{
		"create", "--name", "node",
		"--ip", "data:10.81.0.11/24",
		"--network", "admin",
		"--mac", "admin:02-00-00-00-80-11",
		"--network", "data",
	})
	if code != 0 {
		t.Fatalf("create code = %d, stderr = %q", code, stderr.String())
	}
	machine, err := c.Store.Resolve("node")
	if err != nil {
		t.Fatal(err)
	}
	if len(machine.NICs) != 2 || machine.NICs[0].NetworkName != "admin" || machine.NICs[1].NetworkName != "data" {
		t.Fatalf("ordered NICs = %#v", machine.NICs)
	}
	if machine.NICs[0].MAC != "02:00:00:00:80:11" || machine.NICs[1].IP != "10.81.0.11/24" {
		t.Fatalf("configured NIC values = %#v", machine.NICs)
	}
	if want := vmnetwork.MACForAttachment(machine.ID, "data-id"); machine.NICs[1].MAC != want {
		t.Fatalf("derived MAC = %q, want %q", machine.NICs[1].MAC, want)
	}
}

func TestCreateRejectsUnqualifiedMultiNICIntent(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	for _, network := range []domain.Network{{ID: "one-id", Name: "one"}, {ID: "two-id", Name: "two"}} {
		if err := c.Store.AddNetwork(network); err != nil {
			t.Fatal(err)
		}
	}
	if code := c.Run([]string{"create", "--name", "node", "--network", "one", "--network", "two", "--ip", "10.0.0.2/24"}); code != 1 {
		t.Fatalf("create code = %d, want 1", code)
	}
	if !strings.Contains(stderr.String(), "IP address does not identify a network") {
		t.Fatalf("stderr = %q", stderr.String())
	}
}

func TestCompletionReturnsMatchingUUIDs(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	for _, machine := range []domain.Machine{
		{ID: "aa000000-0000-4000-8000-000000000000", Name: "one", State: domain.MachineStopped},
		{ID: "ab000000-0000-4000-8000-000000000000", Name: "two", State: domain.MachineStopped},
		{ID: "bb000000-0000-4000-8000-000000000000", Name: "three", State: domain.MachineStopped},
	} {
		if err := c.Store.Add(machine); err != nil {
			t.Fatal(err)
		}
	}
	if code := c.Run([]string{"__complete", "start", "a"}); code != 0 {
		t.Fatalf("completion code = %d", code)
	}
	output := stdout.String()
	if !strings.Contains(output, "aa000000") || !strings.Contains(output, "ab000000") || strings.Contains(output, "bb000000") {
		t.Fatalf("unexpected completions: %q", output)
	}
}

func TestShellCompletionOffersCommandSeparatorAfterMachine(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	if code := c.Run([]string{"__complete", "shell", "node", ""}); code != 0 {
		t.Fatalf("completion code = %d, stderr = %q", code, stderr.String())
	}
	if got, want := stdout.String(), "--\n"; got != want {
		t.Fatalf("completion = %q, want %q", got, want)
	}
}

func TestCompletionIncludesNetworkExportCommandsAndNames(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Store = state.New(t.TempDir())
	c.Reconciler = nil
	if err := c.Store.AddNetwork(domain.Network{ID: "network-id", Name: "provisioning"}); err != nil {
		t.Fatal(err)
	}
	if code := c.Run([]string{"__complete", "network", "e"}); code != 0 || !strings.Contains(stdout.String(), "export") {
		t.Fatalf("network command completion = %d, %q", code, stdout.String())
	}
	stdout.Reset()
	if code := c.Run([]string{"__complete", "network", "export", "pro"}); code != 0 || stdout.String() != "provisioning\n" {
		t.Fatalf("network name completion = %d, %q", code, stdout.String())
	}
}

func TestCompletionScripts(t *testing.T) {
	for _, shell := range []string{"bash", "zsh", "fish"} {
		var stdout, stderr bytes.Buffer
		if code := New(&stdout, &stderr).Run([]string{"completion", shell}); code != 0 || !strings.Contains(stdout.String(), "__complete") {
			t.Fatalf("completion %s = %d, %q, %q", shell, code, stdout.String(), stderr.String())
		}
	}
}

func TestProfilesListsBuiltinAarch64Profile(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := New(&stdout, &stderr).Run([]string{"profiles"}); code != 0 {
		t.Fatalf("profiles code = %d, stderr = %q", code, stderr.String())
	}
	if output := stdout.String(); !strings.Contains(output, "aarch64-nic") || !strings.Contains(output, "virtio-net-pci") {
		t.Fatalf("profiles output = %q", output)
	}
}

func TestUnknownCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := New(&stdout, &stderr).Run([]string{"wat"})
	if code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
	want := "vm: unknown command \"wat\"\n" +
		"  requested command: wat\n" +
		"  hint: run 'vm help' to see available commands\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}

func TestUnsupportedOptionIsStructured(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	reconciled := false
	c.Reconciler = runtimeReconcilerFunc(func(context.Context) error {
		reconciled = true
		return nil
	})
	code := c.Run([]string{"run", "--memroy", "2048"})
	if code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
	want := "vm: option is not supported\n" +
		"  command: vm run\n" +
		"  received option: --memroy\n" +
		"  hint: run 'vm help' for command usage\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
	if reconciled {
		t.Fatal("invalid command options reconciled runtime state")
	}
}

func TestInvalidDurationOptionIsStructured(t *testing.T) {
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Reconciler = nil
	code := c.Run([]string{"health", "--timeout", "soon", "node"})
	if code != 2 {
		t.Fatalf("code = %d, want 2", code)
	}
	want := "vm: option value is invalid\n" +
		"  command: vm health\n" +
		"  option: --timeout\n" +
		"  received value: soon\n" +
		"  expected: a duration such as '30s' or '2m'\n" +
		"  hint: run 'vm help' for command usage\n"
	if stderr.String() != want {
		t.Fatalf("stderr = %q, want %q", stderr.String(), want)
	}
}

func TestImageExportImportRoundTripAndIdempotency(t *testing.T) {
	sourceDir, destinationDir := t.TempDir(), t.TempDir()
	disk := filepath.Join(t.TempDir(), "disk.qcow2")
	if err := os.WriteFile(disk, []byte("portable image"), 0o600); err != nil {
		t.Fatal(err)
	}
	sourceStore := state.New(sourceDir)
	sourceImage, err := sourceStore.PublishImage(domain.Image{
		ID: "source-version", Tag: "demo/base", DiskPath: disk, Format: "qcow2",
		Arch: "x86_64", CPUs: 2, MemoryMiB: 1024, CreatedAt: time.Now().UTC().Add(-time.Hour),
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sourceStore.Close(); err != nil {
		t.Fatal(err)
	}
	artifact := filepath.Join(t.TempDir(), "base.vmi")
	var exportOut, exportErr bytes.Buffer
	exporter := New(&exportOut, &exportErr)
	exporter.Reconciler = nil
	if code := exporter.Run([]string{"--state-dir", sourceDir, "image", "export", "demo/base", "--output", artifact}); code != 0 {
		t.Fatalf("export code = %d, stderr = %q", code, exportErr.String())
	}
	if strings.TrimSpace(exportOut.String()) != sourceImage.Hash {
		t.Fatalf("export output = %q", exportOut.String())
	}
	var importOut, importErr bytes.Buffer
	importer := New(&importOut, &importErr)
	importer.Reconciler = nil
	if code := importer.Run([]string{"--state-dir", destinationDir, "image", "import", artifact, "--tag", "copied/base"}); code != 0 {
		t.Fatalf("import code = %d, stderr = %q", code, importErr.String())
	}
	destinationStore := state.New(destinationDir)
	images, err := destinationStore.ListImages()
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 1 || images[0].Tag != "copied/base" || images[0].Version != 1 || images[0].Hash != sourceImage.Hash {
		t.Fatalf("imported images = %#v", images)
	}
	if !images[0].CreatedAt.After(sourceImage.CreatedAt) {
		t.Fatalf("import timestamp %s did not remain local after source timestamp %s", images[0].CreatedAt, sourceImage.CreatedAt)
	}
	if err := destinationStore.Close(); err != nil {
		t.Fatal(err)
	}
	importOut.Reset()
	importErr.Reset()
	importer = New(&importOut, &importErr)
	importer.Reconciler = nil
	if code := importer.Run([]string{"--state-dir", destinationDir, "image", "import", artifact, "--tag", "copied/base"}); code != 0 {
		t.Fatalf("idempotent import code = %d, stderr = %q", code, importErr.String())
	}
	destinationStore = state.New(destinationDir)
	images, err = destinationStore.ListImages()
	if err != nil || len(images) != 1 {
		t.Fatalf("idempotent import created versions: %#v, %v", images, err)
	}
}

func TestImageImportRequiresReplaceForExistingName(t *testing.T) {
	sourceDir, destinationDir := t.TempDir(), t.TempDir()
	makeImage := func(storeDir, id, name, contents string) domain.Image {
		t.Helper()
		disk := filepath.Join(t.TempDir(), "disk.raw")
		if err := os.WriteFile(disk, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		store := state.New(storeDir)
		image, err := store.PublishImage(domain.Image{ID: id, Tag: name, DiskPath: disk, Format: "raw", Arch: "x86_64", CreatedAt: time.Now().UTC()})
		if err != nil {
			t.Fatal(err)
		}
		if err := store.Close(); err != nil {
			t.Fatal(err)
		}
		return image
	}
	wanted := makeImage(sourceDir, "wanted", "base", "wanted")
	_ = makeImage(destinationDir, "existing", "base", "existing")
	artifact := filepath.Join(t.TempDir(), "wanted.vmi")
	var stdout, stderr bytes.Buffer
	c := New(&stdout, &stderr)
	c.Reconciler = nil
	if code := c.Run([]string{"--state-dir", sourceDir, "image", "export", "base", "--output", artifact}); code != 0 {
		t.Fatalf("export failed: %s", stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	c = New(&stdout, &stderr)
	c.Reconciler = nil
	if code := c.Run([]string{"--state-dir", destinationDir, "image", "import", artifact}); code == 0 {
		t.Fatal("import moved existing name without --replace")
	}
	if !strings.Contains(stderr.String(), "--replace") {
		t.Fatalf("collision diagnostic = %q", stderr.String())
	}
	stdout.Reset()
	stderr.Reset()
	c = New(&stdout, &stderr)
	c.Reconciler = nil
	if code := c.Run([]string{"--state-dir", destinationDir, "image", "import", artifact, "--replace"}); code != 0 {
		t.Fatalf("replace import failed: %s", stderr.String())
	}
	store := state.New(destinationDir)
	images, err := store.ListImages()
	if err != nil || len(images) != 2 || images[1].Version != 2 || images[1].Hash != wanted.Hash || !images[1].Current {
		t.Fatalf("replacement versions = %#v, %v", images, err)
	}
}

func TestImageExportImportStreamsContainNoStatusBytes(t *testing.T) {
	sourceDir, destinationDir := t.TempDir(), t.TempDir()
	disk := filepath.Join(t.TempDir(), "disk.raw")
	if err := os.WriteFile(disk, []byte("streamed image"), 0o600); err != nil {
		t.Fatal(err)
	}
	store := state.New(sourceDir)
	want, err := store.PublishImage(domain.Image{ID: "stream-source", Tag: "stream/base", DiskPath: disk, Format: "raw", Arch: "x86_64", CreatedAt: time.Now().UTC()})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	var stream, stderr bytes.Buffer
	exporter := New(&stream, &stderr)
	exporter.Reconciler = nil
	if code := exporter.Run([]string{"--state-dir", sourceDir, "image", "export", "stream/base", "--output", "-"}); code != 0 {
		t.Fatalf("stream export failed: %s", stderr.String())
	}
	var stdout bytes.Buffer
	importer := New(&stdout, &stderr)
	importer.Stdin = bytes.NewReader(stream.Bytes())
	importer.Reconciler = nil
	if code := importer.Run([]string{"--state-dir", destinationDir, "image", "import", "-"}); code != 0 {
		t.Fatalf("stream import failed: %s", stderr.String())
	}
	if strings.TrimSpace(stdout.String()) != want.Hash {
		t.Fatalf("stream import output = %q", stdout.String())
	}
}
