package probe

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identity"
)

type Dialer interface {
	DialContext(context.Context, uint32, uint32) (net.Conn, error)
}

type SSHProvider struct {
	Dialer     Dialer
	StateDir   string
	Executable func() (string, error)
}

func (p SSHProvider) Check(ctx context.Context, machine domain.Machine, spec domain.ProbeSpec) domain.ProbeObservation {
	if len(spec.Command) == 0 {
		conn, err := p.Dialer.DialContext(ctx, machine.VsockCID, 22)
		if err != nil {
			return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: connectionReason(ctx, err)}
		}
		defer conn.Close()
		deadline, ok := ctx.Deadline()
		if ok {
			_ = conn.SetReadDeadline(deadline)
		} else {
			_ = conn.SetReadDeadline(time.Now().Add(spec.Timeout.Duration()))
		}
		banner := make([]byte, 4)
		if _, err := io.ReadFull(conn, banner); err != nil {
			return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: connectionReason(ctx, err)}
		}
		if string(banner) != "SSH-" {
			return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: "invalid SSH response"}
		}
		return domain.ProbeObservation{Status: domain.ProbeHealthy, Detail: "SSH banner received"}
	}
	managedIdentity, err := identity.Ensure(p.StateDir + "/ssh")
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: err.Error()}
	}
	executable := "vm"
	if p.Executable != nil {
		executable, err = p.Executable()
	} else {
		executable, err = os.Executable()
	}
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: err.Error()}
	}
	user := spec.User
	if user == "" {
		user = machine.SSHUser
	}
	if user == "" {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "SSH probe has no user"}
	}
	proxy := shellQuote(executable) + " _vsock-connect " + strconv.FormatUint(uint64(machine.VsockCID), 10) + " 22"
	args := []string{"-i", managedIdentity.PrivateKeyPath, "-o", "IdentitiesOnly=yes", "-o", "UserKnownHostsFile=/dev/null", "-o", "StrictHostKeyChecking=no", "-o", "LogLevel=ERROR", "-o", "BatchMode=yes", "-o", "ProxyCommand=" + proxy, user + "@vm-" + machine.ID}
	remoteCommand := make([]string, 0, len(spec.Command))
	for _, argument := range spec.Command {
		remoteCommand = append(remoteCommand, shellQuote(argument))
	}
	args = append(args, strings.Join(remoteCommand, " "))
	command := exec.CommandContext(ctx, "ssh", args...)
	var stdout, stderr cappedBuffer
	command.Stdout, command.Stderr = &stdout, &stderr
	err = command.Run()
	if err == nil {
		return domain.ProbeObservation{Status: domain.ProbeHealthy, Detail: "command completed"}
	}
	if exit, ok := err.(*exec.ExitError); ok {
		code := exit.ExitCode()
		return domain.ProbeObservation{Status: domain.ProbeUnhealthy, ExitCode: &code, Detail: fmt.Sprintf("command exited with status %d", code)}
	}
	return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "SSH client could not be started"}
}

type cappedBuffer struct{ bytes.Buffer }

func (b *cappedBuffer) Write(value []byte) (int, error) {
	original := len(value)
	remaining := maxDetail + 1 - b.Len()
	if remaining > 0 {
		if len(value) > remaining {
			value = value[:remaining]
		}
		_, _ = b.Buffer.Write(value)
	}
	return original, nil
}

func shellQuote(value string) string { return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'" }
