package network

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
)

type recordingRunner struct {
	commands []string
	err      error
}

type fakeProcesses struct {
	next    int
	stopped []int
}

func fakeNetworkFiles(t *testing.T, manager *LinuxManager) {
	t.Helper()
	manager.OpenTap = func(context.Context, int, string) (*os.File, error) { return os.Open("/dev/null") }
	manager.OpenNetNS = func(int) (*os.File, error) { return os.Open("/dev/null") }
}

func (p *fakeProcesses) Start(context.Context) (int, error) { return p.next, nil }
func (p *fakeProcesses) Stop(pid int) error {
	p.stopped = append(p.stopped, pid)
	return nil
}
func (p *fakeProcesses) Alive(pid int) bool { return pid == p.next }

func (r *recordingRunner) Run(_ context.Context, name string, args ...string) error {
	r.commands = append(r.commands, name+" "+strings.Join(args, " "))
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
