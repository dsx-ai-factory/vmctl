package network

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strconv"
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
	manager := &LinuxManager{
		Store: store, Runner: runner, Processes: &fakeProcesses{next: 4242}, RuntimeDir: t.TempDir(),
		EgressArgs: func(context.Context) ([]string, error) {
			return []string{"--ipv4-only", "--interface", "eth0", "--outbound-if4", "eth0"}, nil
		},
	}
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
	if !strings.Contains(joined, "passt --ipv4-only --interface eth0 --outbound-if4 eth0") ||
		!strings.Contains(joined, "--debug --log-file ") || !strings.Contains(joined, "--mtu 1500") ||
		!strings.Contains(joined, "--runas ") || !strings.Contains(joined, "--one-off --socket ") {
		t.Fatalf("passt was not started as a same-user, single-client service:\n%s", joined)
	}
}

func TestPasstCommandMatchRequiresExecutableAndExactSocket(t *testing.T) {
	socket := "/tmp/vm/one/passt.sock"
	if !passtCommandMatches([]byte("/usr/local/bin/passt.avx2\x00--one-off\x00--socket\x00"+socket+"\x00"), socket) {
		t.Fatal("valid passt process did not match")
	}
	for _, command := range [][]byte{
		[]byte("/usr/bin/sleep\x00--socket\x00" + socket + "\x00"),
		[]byte("/usr/bin/passt\x00--socket\x00/tmp/vm/two/passt.sock\x00"),
	} {
		if passtCommandMatches(command, socket) {
			t.Fatalf("unrelated process matched: %q", command)
		}
	}
}

func TestReleaseDoesNotSignalARecycledPID(t *testing.T) {
	dir := t.TempDir()
	pidFile := filepath.Join(dir, "passt.pid")
	if err := os.WriteFile(pidFile, []byte(strconv.Itoa(os.Getpid())), 0o600); err != nil {
		t.Fatal(err)
	}
	manager := &LinuxManager{}
	if err := manager.Release(context.Background(), domain.NetworkAttachment{
		EgressPIDFile: pidFile,
		EgressSocket:  filepath.Join(dir, "passt.sock"),
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pidFile); !os.IsNotExist(err) {
		t.Fatalf("stale PID file remains: %v", err)
	}
}

func TestSelectEgressArgsSkipsPointToPointVPN(t *testing.T) {
	routes := []defaultRoute{{Device: "gpd0"}, {Device: "eno2np1"}}
	args, err := selectEgressArgs(routes, func(name string) bool { return name == "eno2np1" })
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	if joined != "--ipv4-only --interface eno2np1 --outbound-if4 eno2np1" {
		t.Fatalf("passt args = %q", joined)
	}
}

func TestSelectEgressArgsRejectsVPNOnlyHost(t *testing.T) {
	_, err := selectEgressArgs([]defaultRoute{{Device: "gpd0"}}, func(string) bool { return false })
	if err == nil || !strings.Contains(err.Error(), "point-to-point") {
		t.Fatalf("error = %v", err)
	}
}

func TestFirstInterfaceIPv4DNSSkipsLoopbackAndIPv6(t *testing.T) {
	output := "Link 3 (eno2np1): 127.0.0.53 2001:db8::53 172.16.1.1\n"
	if got := firstInterfaceIPv4DNS(output); got != "172.16.1.1" {
		t.Fatalf("DNS = %q", got)
	}
}

func TestSupportedPasstVersion(t *testing.T) {
	for _, version := range []string{"passt 2026_07_16.090d739\n", "passt 2027_01_01.abcd\n"} {
		if !supportedPasstVersion(version) {
			t.Fatalf("supported version rejected: %q", version)
		}
	}
	for _, version := range []string{"passt unknown version\n", "passt 2024_02_20.1e6f92b\n"} {
		if supportedPasstVersion(version) {
			t.Fatalf("unsupported version accepted: %q", version)
		}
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
