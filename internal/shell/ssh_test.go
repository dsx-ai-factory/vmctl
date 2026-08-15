package shell

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identity"
	"github.com/awrenn/vm/internal/subprocess"
)

type recordingRunner struct {
	name           string
	args           []string
	stdin          io.Reader
	stdout, stderr io.Writer
}

func TestInteractiveRunnerNeverCreatesSubcommandDebugLog(t *testing.T) {
	directory := filepath.Join(t.TempDir(), "debug")
	t.Setenv(subprocess.DebugDirectoryEnvironment, directory)
	err := (ExecRunner{}).Run(filepath.Join(t.TempDir(), "missing-ssh"), nil, nil, io.Discard, io.Discard)
	if err == nil {
		t.Fatal("missing interactive command succeeded")
	}
	if _, err := os.Stat(directory); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("interactive command created debug directory: %v", err)
	}
}

func (r *recordingRunner) Run(name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	r.name, r.args = name, args
	r.stdin, r.stdout, r.stderr = stdin, stdout, stderr
	return nil
}

func TestOpenUsesManagedSSHOverVsock(t *testing.T) {
	runner := &recordingRunner{}
	client := Client{
		VMExecutable: "/opt/vm tools/vm",
		Identity:     identity.Identity{PrivateKeyPath: "/state/identity"}, Runner: runner,
	}
	machine := domain.Machine{ID: "abcdef", Name: "node", VsockCID: 42, SSHUser: "ubuntu"}
	if err := client.Open(machine, nil); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(runner.args, " ")
	for _, want := range []string{"-i /state/identity", "UserKnownHostsFile=/dev/null", "StrictHostKeyChecking=no", "LogLevel=ERROR", "ProxyCommand='/opt/vm tools/vm' _vsock-connect 42 22", "ubuntu@vm-abcdef", "-t"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("ssh args missing %q: %s", want, joined)
		}
	}
}

func TestOpenRunsQuotedRemoteCommandWithoutTTY(t *testing.T) {
	runner := &recordingRunner{}
	stdin := strings.NewReader("input")
	var stdout, stderr bytes.Buffer
	client := Client{
		VMExecutable: "/usr/bin/vm",
		Identity:     identity.Identity{PrivateKeyPath: "/state/identity"},
		Runner:       runner,
		Stdin:        stdin,
		Stdout:       &stdout,
		Stderr:       &stderr,
	}
	machine := domain.Machine{ID: "abcdef", Name: "node", VsockCID: 42, SSHUser: "ubuntu"}
	command := []string{"printf", "%s\\n", "two words", "it's literal", "$HOME"}

	if err := client.Open(machine, command); err != nil {
		t.Fatal(err)
	}

	if runner.name != "ssh" {
		t.Fatalf("runner name = %q, want ssh", runner.name)
	}
	if got, want := runner.args[len(runner.args)-2], "ubuntu@vm-abcdef"; got != want {
		t.Fatalf("destination = %q, want %q", got, want)
	}
	if got, want := runner.args[len(runner.args)-1], `'printf' '%s\n' 'two words' 'it'\''s literal' '$HOME'`; got != want {
		t.Fatalf("remote command = %q, want %q", got, want)
	}
	for _, argument := range runner.args {
		if argument == "-t" {
			t.Fatal("remote command unexpectedly allocated a TTY")
		}
	}
	if runner.stdin != stdin || runner.stdout != &stdout || runner.stderr != &stderr {
		t.Fatal("remote command did not preserve standard streams")
	}
}
