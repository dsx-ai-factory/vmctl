package probe

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/awrenn/vm/internal/diagnostic"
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

func (p SSHProvider) Check(ctx context.Context, machine domain.Machine, spec domain.ProbeSpec) (domain.ProbeObservation, error) {
	if len(spec.Command) == 0 {
		if p.Dialer == nil {
			return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "SSH transport provider is unavailable"}, &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "SSH readiness transport provider is unavailable",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
				Hint:   "install or enable the SSH transport provider before retrying",
				Cause:  classifyProviderFailure(ErrDependencyUnavailable, nil),
			}
		}
		conn, err := p.Dialer.DialContext(ctx, machine.VsockCID, 22)
		if err != nil {
			detail, cause := connectionReason(ctx, err)
			return domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: detail}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "SSH readiness connection failed", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: classifyProviderFailure(ErrTransportUnavailable, cause)}
		}
		deadline, ok := ctx.Deadline()
		var deadlineErr error
		if ok {
			deadlineErr = conn.SetReadDeadline(deadline)
		} else {
			deadlineErr = conn.SetReadDeadline(time.Now().Add(spec.Timeout.Duration()))
		}
		if deadlineErr != nil {
			observation := domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "SSH readiness check setup failed"}
			cause := &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "SSH readiness check could not be configured", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: classifyProviderFailure(ErrDependencyUnavailable, deadlineErr)}
			return closeProbeResource(observation, cause, conn, "SSH readiness connection")
		}
		banner := make([]byte, 4)
		if _, err := io.ReadFull(conn, banner); err != nil {
			detail, cause := connectionReason(ctx, err)
			observation := domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: detail}
			failure := &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "SSH readiness response could not be read", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: classifyProviderFailure(ErrTransportUnavailable, cause)}
			return closeProbeResource(observation, failure, conn, "SSH readiness connection")
		}
		if string(banner) != "SSH-" {
			failure := &diagnostic.Error{
				Code: diagnostic.CodeUnavailable, Summary: "SSH readiness response is invalid",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
				Hint:   "verify that the guest SSH service is listening on port 22",
				Cause:  classifyProviderFailure(ErrProtocolViolation, nil),
			}
			return closeProbeResource(domain.ProbeObservation{Status: domain.ProbeUnhealthy, Detail: "invalid SSH response"}, failure, conn, "SSH readiness connection")
		}
		return closeProbeResource(domain.ProbeObservation{Status: domain.ProbeHealthy, Detail: "SSH banner received"}, nil, conn, "SSH readiness connection")
	}
	managedIdentity, err := identity.Ensure(filepath.Join(p.StateDir, "ssh"))
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "managed SSH identity is unavailable"}, &diagnostic.Error{
			Code: diagnostic.CodeUnavailable, Summary: "managed SSH identity is unavailable for readiness check",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: classifyProviderFailure(ErrDependencyUnavailable, err),
		}
	}
	var executable string
	if p.Executable != nil {
		executable, err = p.Executable()
	} else {
		executable, err = os.Executable()
	}
	if err != nil {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "vm executable could not be located"}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm executable could not be located for SSH readiness", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: classifyProviderFailure(ErrDependencyUnavailable, err)}
	}
	user := spec.User
	if user == "" {
		user = machine.SSHUser
	}
	if user == "" {
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "SSH probe has no user"}, &diagnostic.Error{
			Code: diagnostic.CodeInvalidInput, Summary: "SSH readiness probe has no user",
			Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}},
			Hint:   "configure an SSH user for the readiness check and retry",
			Cause:  classifyProviderFailure(ErrInvalidConfiguration, nil),
		}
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
		return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: "SSH client could not be started"}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "SSH readiness command could not be started", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}, Cause: classifyProviderFailure(ErrDependencyUnavailable, err)}
	}
	if result.ExitCode == 0 {
		return domain.ProbeObservation{Status: domain.ProbeHealthy, Detail: "command completed"}, nil
	}
	code := result.ExitCode
	return domain.ProbeObservation{Status: domain.ProbeUnhealthy, ExitCode: &code, Detail: fmt.Sprintf("command exited with status %d", code)}, nil
}
