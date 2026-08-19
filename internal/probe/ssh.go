package probe

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/identity"
	toolssh "github.com/awrenn/vm/internal/clients/ssh"
)

type Dialer interface {
	DialContext(context.Context, uint32, uint32) (net.Conn, error)
}

type SSHProvider struct {
	Dialer     Dialer
	StateDir   string
	Executable func() (string, error)
	SSH        toolssh.Client
}

func (p SSHProvider) Check(ctx context.Context, machine domain.Machine, spec domain.ProbeSpec) domain.ProbeObservation {
	if len(spec.Command) == 0 {
		conn, err := p.Dialer.DialContext(ctx, machine.VsockCID, 22)
		if err != nil {
			return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: connectionReason(ctx, err)}
		}
		defer func() { _ = conn.Close() }()
		deadline, ok := ctx.Deadline()
		var deadlineErr error
		if ok {
			deadlineErr = conn.SetReadDeadline(deadline)
		} else {
			deadlineErr = conn.SetReadDeadline(time.Now().Add(spec.Timeout.Duration()))
		}
		if deadlineErr != nil {
			return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "SSH read deadline could not be configured"}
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
	managedIdentity, err := identity.Ensure(filepath.Join(p.StateDir, "ssh"))
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "managed SSH identity is unavailable"}
	}
	var executable string
	if p.Executable != nil {
		executable, err = p.Executable()
	} else {
		executable, err = os.Executable()
	}
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "vm executable could not be located"}
	}
	user := spec.User
	if user == "" {
		user = machine.SSHUser
	}
	if user == "" {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "SSH probe has no user"}
	}
	client := p.SSH
	if client == nil {
		client = toolssh.NewLive(nil, nil, nil)
	}
	result, err := client.Run(ctx, toolssh.SessionRequest{
		VMExecutable: executable, IdentityPath: managedIdentity.PrivateKeyPath,
		MachineID: machine.ID, VsockCID: machine.VsockCID, User: user,
		Command: spec.Command,
	})
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "SSH client could not be started"}
	}
	if result.ExitCode == 0 {
		return domain.ProbeObservation{Status: domain.ProbeHealthy, Detail: "command completed"}
	}
	code := result.ExitCode
	return domain.ProbeObservation{Status: domain.ProbeUnhealthy, ExitCode: &code, Detail: fmt.Sprintf("command exited with status %d", code)}
}
