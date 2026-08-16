package network

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
	"github.com/awrenn/vm/internal/subprocess"
)

type recordingRunner struct {
	commands []string
	err      error
	run      func(string) error
}

type fakeProcesses struct {
	next       int
	restored   int
	restorePID int
	stopped    []int
}

func fakeNetworkFiles(t *testing.T, manager *LinuxManager) {
	t.Helper()
	manager.OpenTap = func(context.Context, int, string) (*os.File, error) { return os.Open("/dev/null") }
	manager.OpenNetNS = func(int) (*os.File, error) { return os.Open("/dev/null") }
	manager.OpenUserNS = func(int) (*os.File, error) { return os.Open("/dev/null") }
}

func (p *fakeProcesses) Start(context.Context) (int, error) { return p.next, nil }
func (p *fakeProcesses) Restore(_ context.Context, pid int) (int, error) {
	p.restorePID = pid
	return p.restored, nil
}
func (p *fakeProcesses) Stop(pid int) error {
	p.stopped = append(p.stopped, pid)
	return nil
}
func (p *fakeProcesses) Alive(pid int) bool { return pid == p.next || pid == p.restored }

func (r *recordingRunner) Run(_ context.Context, name string, args ...string) error {
	command := name + " " + strings.Join(args, " ")
	r.commands = append(r.commands, command)
	if r.run != nil {
		return r.run(command)
	}
	return r.err
}

func TestMACForIDIsStableAndLocallyAdministered(t *testing.T) {
	a := MACForID("aaaaaaaa-0000-4000-8000-000000000000")
	b := MACForID("aaaaaaaa-0000-4000-8000-000000000000")
	c := MACForID("bbbbbbbb-0000-4000-8000-000000000000")
	if a != b || a == c {
		t.Fatalf("MACs are not stable and distinct: %q %q %q", a, b, c)
	}
	parsed, err := net.ParseMAC(a)
	if err != nil || parsed[0]&0x03 != 0x02 {
		t.Fatalf("MAC is not locally administered unicast: %q", a)
	}
}

func TestManagedNetworkCommandFailureWritesConfiguredDebugLog(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "debug")
	t.Setenv(subprocess.DebugDirectoryEnvironment, directory)
	err := (ExecRunner{}).Run(context.Background(), filepath.Join(t.TempDir(), "missing-network-tool"), "arg")
	var failure *subprocess.Failure
	if !errors.As(err, &failure) || failure.LogPath == "" {
		t.Fatalf("network command error = %v, failure = %#v", err, failure)
	}
	data, readErr := os.ReadFile(failure.LogPath)
	if readErr != nil || !strings.Contains(string(data), "operation: network command") {
		t.Fatalf("debug log = %q, %v", data, readErr)
	}
}

func TestAllowEgressUsesHostRoutedBackend(t *testing.T) {
	store := state.New(t.TempDir())
	runner := &recordingRunner{}
	manager := &LinuxManager{
		Store: store, Runner: runner, Processes: &fakeProcesses{next: 4242}, RuntimeDir: t.TempDir(),
	}
	fakeNetworkFiles(t, manager)
	attachment, err := manager.Prepare(context.Background(), domain.Machine{
		ID: "abcdef00-0000-4000-8000-000000000000", NICs: []domain.MachineNIC{{NetworkName: "default"}}, AllowEgress: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !attachment.AllowEgress {
		t.Fatalf("missing host-routed egress marker: %#v", attachment)
	}
}

func TestPrepareCreatesPureL2BridgeAndTap(t *testing.T) {
	store := state.New(t.TempDir())
	runner := &recordingRunner{}
	manager := &LinuxManager{Store: store, Runner: runner, Processes: &fakeProcesses{next: 4242}}
	fakeNetworkFiles(t, manager)
	attachment, err := manager.Prepare(context.Background(), domain.Machine{ID: "abcdef00-0000-4000-8000-000000000000", NICs: []domain.MachineNIC{{NetworkName: "default"}}})
	if err != nil {
		t.Fatal(err)
	}
	if len(attachment.NICs) != 1 || len(attachment.NICs[0].Tap) > 15 || len(attachment.NICs[0].Bridge) > 15 {
		t.Fatalf("interface names exceed Linux limit: %#v", attachment)
	}
	joined := strings.Join(runner.commands, "\n")
	for _, want := range []string{"nsenter --target 4242 --user --preserve-credentials --net -- sh", attachment.NICs[0].Bridge, attachment.NICs[0].Tap, "ip tuntap add", "1500"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("commands missing %q:\n%s", want, joined)
		}
	}
	for _, forbidden := range []string{"address add", "dhcp", "nft", "masquerade"} {
		if strings.Contains(strings.ToLower(joined), forbidden) {
			t.Fatalf("pure L2 preparation contains %q:\n%s", forbidden, joined)
		}
	}
}

func TestDestroyReportsNamespacePrivilegeRequirement(t *testing.T) {
	runner := &recordingRunner{err: errors.New("nsenter: permission denied")}
	store := state.New(t.TempDir())
	if err := store.Add(domain.Machine{ID: "machine-id", Name: "node", State: domain.MachineRunning, Runtime: &domain.Runtime{NamespacePID: 4242}}); err != nil {
		t.Fatal(err)
	}
	manager := &LinuxManager{
		Store:     store,
		Runner:    runner,
		Processes: &fakeProcesses{next: 4242},
	}
	err := manager.Destroy(context.Background(), domain.Network{Name: "provisioning", Bridge: "vmbnetwork"})
	var privilege *HostPrivilegeError
	if !errors.As(err, &privilege) || privilege.RequiredCapability() != "CAP_SYS_ADMIN" {
		t.Fatalf("Destroy error = %v, want CAP_SYS_ADMIN HostPrivilegeError", err)
	}
}

func TestPrepareCreatesOneTapPerOrderedNIC(t *testing.T) {
	store := state.New(t.TempDir())
	for _, network := range []domain.Network{
		{ID: "admin-id", Name: "admin", Bridge: "vmbadmin", MTU: 1500},
		{ID: "data-id", Name: "data", Bridge: "vmbdata", MTU: 1400},
	} {
		if err := store.AddNetwork(network); err != nil {
			t.Fatal(err)
		}
	}
	runner := &recordingRunner{}
	manager := &LinuxManager{Store: store, Runner: runner, Processes: &fakeProcesses{next: 4242}}
	fakeNetworkFiles(t, manager)
	attachment, err := manager.Prepare(context.Background(), domain.Machine{
		ID:   "abcdef00-0000-4000-8000-000000000000",
		NICs: []domain.MachineNIC{{NetworkName: "admin"}, {NetworkName: "data"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(attachment.NICs) != 2 || attachment.NICs[0].Tap == attachment.NICs[1].Tap {
		t.Fatalf("attachments = %#v", attachment.NICs)
	}
	joined := strings.Join(runner.commands, "\n")
	for _, want := range []string{"vmbadmin", "vmbdata", "1500", "1400"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("commands missing %q:\n%s", want, joined)
		}
	}
}

func TestPrepareRestoresNamespaceRetainedByRunningQEMU(t *testing.T) {
	store := state.New(t.TempDir())
	pidFile := filepath.Join(t.TempDir(), "qemu.pid")
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(domain.Machine{
		ID: "running-machine", Name: "running", State: domain.MachineRunning,
		Runtime: &domain.Runtime{PIDFile: pidFile, NamespacePID: 111},
	}); err != nil {
		t.Fatal(err)
	}
	processes := &fakeProcesses{next: 4242, restored: 5252}
	runner := &recordingRunner{}
	manager := &LinuxManager{Store: store, Runner: runner, Processes: processes}
	fakeNetworkFiles(t, manager)
	attachment, err := manager.Prepare(context.Background(), domain.Machine{
		ID: "new-machine", NICs: []domain.MachineNIC{{NetworkName: "default"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if processes.restorePID != os.Getpid() || attachment.NamespacePID != 5252 || attachment.NamespaceHolderPID != 5252 {
		t.Fatalf("namespace was not restored: pid=%d attachment=%#v", processes.restorePID, attachment)
	}
	if joined := strings.Join(runner.commands, "\n"); !strings.Contains(joined, "nsenter --target 5252") {
		t.Fatalf("network was not prepared in restored namespace:\n%s", joined)
	}
}

func TestReleaseIsIdempotentWhenNamespaceDisappears(t *testing.T) {
	store := state.New(t.TempDir())
	pidFile := filepath.Join(t.TempDir(), "qemu.pid")
	if err := os.WriteFile(pidFile, []byte("4242\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(domain.Machine{
		ID: "abcdef00-0000-4000-8000-000000000000", Name: "node", State: domain.MachineRunning,
		Runtime: &domain.Runtime{PIDFile: pidFile, NICs: []domain.RuntimeNIC{{Tap: "vmttest"}}, NamespacePID: 4242},
	}); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{err: syscall.EINVAL}
	manager := &LinuxManager{Store: store, Runner: runner, Processes: &fakeProcesses{next: 4242}}
	if err := manager.Release(context.Background(), domain.NetworkAttachment{NICs: []domain.NICAttachment{{Tap: "vmttest"}}}); err != nil {
		t.Fatalf("Release returned an error after namespace teardown: %v", err)
	}
	if len(runner.commands) != 1 {
		t.Fatalf("release attempts = %d, want 1", len(runner.commands))
	}
}

func TestNewExportHasStableLinuxIdentity(t *testing.T) {
	network := domain.Network{ID: "network-id", MTU: 9000}
	now := time.Date(2026, 8, 14, 12, 0, 0, 0, time.UTC)
	first := NewExport(network, "aaaaaaaa-0000-4000-8000-000000000000", now)
	second := NewExport(network, "aaaaaaaa-0000-4000-8000-000000000000", now)
	if first != second {
		t.Fatalf("NewExport identity is unstable: %#v %#v", first, second)
	}
	if len(first.HostInterface) > 15 || len(first.NetworkInterface) > 15 {
		t.Fatalf("export interface names exceed Linux limit: %#v", first)
	}
	mac, err := net.ParseMAC(first.HostMAC)
	if err != nil || mac[0]&0x03 != 0x02 {
		t.Fatalf("export MAC is not locally administered unicast: %q", first.HostMAC)
	}
}

func TestPublishCreatesHostVethAndAttachesPeerLive(t *testing.T) {
	store := state.New(t.TempDir())
	network := domain.Network{ID: "network-id", Name: "provisioning", Bridge: "vmbnetwork", MTU: 1500}
	if err := store.AddNetwork(network); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(domain.Machine{ID: "machine", Name: "node", State: domain.MachineRunning, Runtime: &domain.Runtime{NamespacePID: 4242}}); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{run: func(command string) error {
		if strings.Contains(command, "ip link show dev") {
			return errors.New("exit status 1")
		}
		return nil
	}}
	manager := &LinuxManager{Store: store, Runner: runner, Processes: &fakeProcesses{next: 4242}, LookupHostLink: func(string) (HostLink, bool, error) {
		return HostLink{}, false, nil
	}, LookupExportNamespace: func() (ExportNamespace, bool) {
		return ExportNamespace{Network: "/proc/fake/fd/7", User: "/proc/fake/fd/8"}, true
	}, EnterExportNamespace: func(context.Context, ExportNamespace) (int, func(), error) { return 4242, func() {}, nil }}
	export := NewExport(network, "aaaaaaaa-0000-4000-8000-000000000000", time.Now())
	if err := manager.Publish(context.Background(), network, export); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(runner.commands, "\n")
	for _, want := range []string{
		"ip link add name " + export.HostInterface,
		"ip link set dev " + export.NetworkInterface + " netns 4242",
		"master " + network.Bridge + " up",
		"ip link set dev " + export.HostInterface + " up",
	} {
		if !strings.Contains(joined, want) {
			t.Fatalf("publish commands missing %q:\n%s", want, joined)
		}
	}
}

func TestPublishReportsHostNetworkPrivilegeAndRollsBack(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(domain.Machine{ID: "machine", Name: "node", State: domain.MachineRunning, Runtime: &domain.Runtime{NamespacePID: 4242}}); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{run: func(command string) error {
		if strings.Contains(command, "ip link show dev") {
			return errors.New("exit status 1")
		}
		if strings.Contains(command, "ip link add") {
			return syscall.EPERM
		}
		return nil
	}}
	manager := &LinuxManager{Store: store, Runner: runner, Processes: &fakeProcesses{next: 4242}, LookupHostLink: func(string) (HostLink, bool, error) {
		return HostLink{}, false, nil
	}, LookupExportNamespace: func() (ExportNamespace, bool) {
		return ExportNamespace{Network: "/proc/fake/fd/7", User: "/proc/fake/fd/8"}, true
	}}
	network := domain.Network{ID: "network-id", Name: "provisioning", Bridge: "vmbnetwork", MTU: 1500}
	err := manager.Publish(context.Background(), network, NewExport(network, "export-id", time.Now()))
	var privilege *HostPrivilegeError
	if !errors.As(err, &privilege) || privilege.Operation != "publish host veth" {
		t.Fatalf("Publish error = %T %v, want host privilege error", err, err)
	}
}

func TestObserveRecognizesPeerMovedToConsumer(t *testing.T) {
	store := state.New(t.TempDir())
	if err := store.Add(domain.Machine{ID: "machine", Name: "node", State: domain.MachineRunning, Runtime: &domain.Runtime{NamespacePID: 4242}}); err != nil {
		t.Fatal(err)
	}
	runner := &recordingRunner{}
	manager := &LinuxManager{Store: store, Runner: runner, Processes: &fakeProcesses{next: 4242}, LookupHostLink: func(string) (HostLink, bool, error) {
		return HostLink{}, false, nil
	}, LookupExportNamespace: func() (ExportNamespace, bool) {
		return ExportNamespace{Network: "/proc/fake/fd/7", User: "/proc/fake/fd/8"}, true
	}}
	network := domain.Network{ID: "network-id", Name: "provisioning", Bridge: "vmbnetwork", MTU: 1500}
	observed, err := manager.Observe(context.Background(), network, NewExport(network, "export-id", time.Now()))
	if err != nil || observed != domain.ExportRuntimeAttached {
		t.Fatalf("Observe = %q, %v, want attached", observed, err)
	}
}
