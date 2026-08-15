package shell

import (
	"errors"
	"io"
	"os/exec"
	"strconv"
	"strings"

	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identity"
)

type Runner interface {
	Run(string, []string, io.Reader, io.Writer, io.Writer) error
}

type ExecRunner struct{}

func (ExecRunner) Run(name string, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	command := exec.Command(name, args...)
	command.Stdin, command.Stdout, command.Stderr = stdin, stdout, stderr
	return command.Run()
}

type Client struct {
	VMExecutable string
	Identity     identity.Identity
	Runner       Runner
	Stdin        io.Reader
	Stdout       io.Writer
	Stderr       io.Writer
}

func (c Client) Open(machine domain.Machine, remoteCommand []string) error {
	if machine.VsockCID < 3 {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "machine does not expose a shell connection", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "missing field", Value: "vsock CID"}}, Hint: "recreate the machine with a valid runtime configuration"}
	}
	user := machine.SSHUser
	if user == "" {
		user = "vm"
	}
	proxy := shellQuote(c.VMExecutable) + " _vsock-connect " + strconv.FormatUint(uint64(machine.VsockCID), 10) + " 22"
	alias := "vm-" + machine.ID
	args := []string{
		"-i", c.Identity.PrivateKeyPath,
		"-o", "IdentitiesOnly=yes",
		"-o", "UserKnownHostsFile=/dev/null",
		"-o", "StrictHostKeyChecking=no",
		"-o", "LogLevel=ERROR",
		"-o", "ProxyCommand=" + proxy,
	}
	if len(remoteCommand) == 0 {
		args = append(args, "-t")
	}
	args = append(args, user+"@"+alias)
	if len(remoteCommand) > 0 {
		quoted := make([]string, 0, len(remoteCommand))
		for _, argument := range remoteCommand {
			quoted = append(quoted, shellQuote(argument))
		}
		args = append(args, strings.Join(quoted, " "))
	}
	if err := c.Runner.Run("ssh", args, c.Stdin, c.Stdout, c.Stderr); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "SSH client is not installed", Fields: []diagnostic.Field{{Label: "required executable", Value: "ssh"}}, Hint: "install an OpenSSH client and retry", Cause: err}
		}
		var exit *exec.ExitError
		if errors.As(err, &exit) {
			return err
		}
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "SSH client could not be started", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "executable", Value: "ssh"}}, Cause: err}
	}
	return nil
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
