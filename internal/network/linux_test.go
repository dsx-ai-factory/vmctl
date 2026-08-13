package network

import (
	"context"
	"net"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/state"
)

type recordingRunner struct{ commands []string }

type fakeProcesses struct {
	next    int
	stopped []int
}

func (p *fakeProcesses) Start(context.Context) (int, error) { return p.next, nil }
func (p *fakeProcesses) Stop(pid int) error {
	p.stopped = append(p.stopped, pid)
	return nil
}
func (p *fakeProcesses) Alive(pid int) bool { return pid == p.next }

func (r *recordingRunner) Run(_ context.Context, name string, args ...string) error {
	r.commands = append(r.commands, name+" "+strings.Join(args, " "))
	return nil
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

func TestAllowEgressStartsPasstSeparately(t *testing.T) {
	store := state.New(t.TempDir())
	runner := &recordingRunner{}
	manager := &LinuxManager{Store: store, Runner: runner, Processes: &fakeProcesses{next: 4242}, RuntimeDir: t.TempDir()}
	attachment, err := manager.Prepare(context.Background(), domain.Machine{
		ID: "abcdef00-0000-4000-8000-000000000000", Network: "default", AllowEgress: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if attachment.EgressSocket == "" || attachment.EgressPIDFile == "" {
		t.Fatalf("missing egress runtime paths: %#v", attachment)
	}
	joined := strings.Join(runner.commands, "\n")
	if !strings.Contains(joined, "passt --ipv4-only --mac-addr "+MACForID("egress:abcdef00-0000-4000-8000-000000000000")+" --socket ") {
		t.Fatalf("passt was not started:\n%s", joined)
	}
}

func TestPrepareCreatesPureL2BridgeAndTap(t *testing.T) {
	store := state.New(t.TempDir())
	runner := &recordingRunner{}
	manager := &LinuxManager{Store: store, Runner: runner, Processes: &fakeProcesses{next: 4242}}
	attachment, err := manager.Prepare(context.Background(), domain.Machine{ID: "abcdef00-0000-4000-8000-000000000000", Network: "default"})
	if err != nil {
		t.Fatal(err)
	}
	if len(attachment.Tap) > 15 || len(attachment.Bridge) > 15 {
		t.Fatalf("interface names exceed Linux limit: %#v", attachment)
	}
	joined := strings.Join(runner.commands, "\n")
	for _, want := range []string{"nsenter --target 4242 --user --preserve-credentials --net -- sh", attachment.Bridge, attachment.Tap, "ip tuntap add", "1500"} {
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
