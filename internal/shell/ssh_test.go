package shell

import (
	"io"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identity"
)

type recordingRunner struct {
	name string
	args []string
}

func (r *recordingRunner) Run(name string, args []string, _ io.Reader, _, _ io.Writer) error {
	r.name, r.args = name, args
	return nil
}

func TestOpenUsesManagedSSHOverVsock(t *testing.T) {
	runner := &recordingRunner{}
	client := Client{
		VMExecutable: "/opt/vm tools/vm", KnownHosts: "/state/known_hosts",
		Identity: identity.Identity{PrivateKeyPath: "/state/identity"}, Runner: runner,
	}
	machine := domain.Machine{ID: "abcdef", Name: "node", VsockCID: 42, SSHUser: "ubuntu"}
	if err := client.Open(machine, nil); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(runner.args, " ")
	for _, want := range []string{"-i /state/identity", "UserKnownHostsFile=/state/known_hosts", "HostKeyAlias=vm-abcdef", "ProxyCommand='/opt/vm tools/vm' _vsock-connect 42 22", "ubuntu@vm-abcdef", "-t"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("ssh args missing %q: %s", want, joined)
		}
	}
}
