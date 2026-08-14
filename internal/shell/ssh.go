package shell

import (
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"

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
		return fmt.Errorf("open shell to %q: %w", machine.Name, err)
	}
	return nil
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}
