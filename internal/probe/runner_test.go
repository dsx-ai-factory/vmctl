package probe

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/awrenn/vm/internal/domain"
	toolssh "github.com/awrenn/vm/internal/clients/ssh"
	sshdry "github.com/awrenn/vm/internal/clients/ssh/dryrun"
)

type fakeProvider struct {
	statuses []domain.ProbeStatus
	calls    int
}

func (p *fakeProvider) Check(context.Context, domain.Machine, domain.ProbeSpec) domain.ProbeObservation {
	status := p.statuses[p.calls]
	p.calls++
	return domain.ProbeObservation{Status: status, Detail: string(status)}
}

func TestRunnerAttemptsAndBootScopedObservation(t *testing.T) {
	provider := &fakeProvider{statuses: []domain.ProbeStatus{domain.ProbeUnhealthy, domain.ProbeHealthy}}
	runner := Runner{Providers: map[string]Provider{"fake": provider}, Now: func() time.Time { return time.Unix(10, 0) }}
	machine := domain.Machine{Name: "node", Runtime: &domain.Runtime{BootID: "boot-2"}, Probes: &domain.ProbeRegistration{Health: &domain.ProbeSpec{Provider: "fake", Timeout: domain.ProbeDuration(time.Second), Interval: domain.ProbeDuration(time.Millisecond), Attempts: 2}}}
	observation := runner.Check(t.Context(), machine, "health")
	if observation.Status != domain.ProbeHealthy || observation.BootID != "boot-2" || provider.calls != 2 {
		t.Fatalf("observation = %#v, calls = %d", observation, provider.calls)
	}
}

func TestSSHReadinessWaitSupportsMultipleReboots(t *testing.T) {
	provider := &fakeProvider{statuses: []domain.ProbeStatus{
		domain.ProbeHealthy, domain.ProbeUnhealthy,
		domain.ProbeHealthy, domain.ProbeUnhealthy,
		domain.ProbeHealthy,
	}}
	runner := Runner{Providers: map[string]Provider{"ssh": provider}}
	machine := domain.Machine{Name: "node", Probes: &domain.ProbeRegistration{Readiness: &domain.ProbeSpec{
		Provider: "ssh", Reboots: 2, Timeout: domain.ProbeDuration(time.Second),
		Interval: domain.ProbeDuration(time.Millisecond), Attempts: 1,
	}}}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	observation, err := runner.Wait(ctx, machine, "readiness")
	if err != nil || observation.Status != domain.ProbeHealthy || provider.calls != 5 {
		t.Fatalf("observation = %#v, calls = %d, error = %v", observation, provider.calls, err)
	}
}

func TestRunnerWaitExplainsUnavailableReadinessCheck(t *testing.T) {
	runner := Runner{Providers: map[string]Provider{
		"ssh": unavailableProvider{detail: "SSH client could not be started"},
	}}
	machine := domain.Machine{Name: "network", Probes: &domain.ProbeRegistration{Readiness: &domain.ProbeSpec{
		Provider: "ssh", Timeout: domain.ProbeDuration(time.Second),
		Interval: domain.ProbeDuration(time.Millisecond), Attempts: 1,
	}}}

	_, err := runner.Wait(t.Context(), machine, "readiness")
	want := "machine readiness could not be checked\n" +
		"  machine: network\n" +
		"  check: SSH\n" +
		"  reason: SSH client could not be started\n" +
		"  hint: verify that an OpenSSH client is installed and executable, then retry"
	if err == nil || err.Error() != want {
		t.Fatalf("Wait() error = %q, want %q", err, want)
	}
}

type unavailableProvider struct{ detail string }

func (p unavailableProvider) Check(context.Context, domain.Machine, domain.ProbeSpec) domain.ProbeObservation {
	return domain.ProbeObservation{Status: domain.ProbeUnavailable, Detail: p.detail}
}

type pipeDialer struct{ dial func() (net.Conn, error) }

func (d pipeDialer) DialContext(context.Context, uint32, uint32) (net.Conn, error) { return d.dial() }

type unixDialerFunc func(context.Context, string, string) (net.Conn, error)

func (f unixDialerFunc) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	return f(ctx, network, address)
}

type deadlineFailureConn struct {
	net.Conn
	err error
}

func (c deadlineFailureConn) SetDeadline(time.Time) error     { return c.err }
func (c deadlineFailureConn) SetReadDeadline(time.Time) error { return c.err }

func TestProbeProvidersReportDeadlineConfigurationFailure(t *testing.T) {
	deadlineErr := errors.New("deadline unsupported")
	connection := func() net.Conn {
		client, server := net.Pipe()
		t.Cleanup(func() { _ = server.Close() })
		return deadlineFailureConn{Conn: client, err: deadlineErr}
	}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()

	tests := []struct {
		name   string
		check  func() domain.ProbeObservation
		detail string
	}{
		{name: "SSH", check: func() domain.ProbeObservation {
			return (SSHProvider{Dialer: pipeDialer{dial: func() (net.Conn, error) { return connection(), nil }}}).Check(ctx, domain.Machine{VsockCID: 42}, domain.ProbeSpec{Timeout: domain.ProbeDuration(time.Second)})
		}, detail: "SSH read deadline could not be configured"},
		{name: "cloud-init", check: func() domain.ProbeObservation {
			provider := CloudInitProvider{Dialer: unixDialerFunc(func(context.Context, string, string) (net.Conn, error) { return connection(), nil })}
			return provider.Check(ctx, domain.Machine{Runtime: &domain.Runtime{SerialPath: "/serial"}}, domain.ProbeSpec{})
		}, detail: "cloud-init read deadline could not be configured"},
		{name: "guest agent", check: func() domain.ProbeObservation {
			provider := GuestAgentProvider{Dialer: unixDialerFunc(func(context.Context, string, string) (net.Conn, error) { return connection(), nil })}
			return provider.Check(ctx, domain.Machine{Runtime: &domain.Runtime{GuestAgentPath: "/agent"}}, domain.ProbeSpec{})
		}, detail: "guest-agent deadline could not be configured"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			observation := test.check()
			if observation.Status != domain.ProbeUnavailable || observation.Detail != test.detail {
				t.Fatalf("observation = %#v", observation)
			}
		})
	}
}

func TestHTTPProviderUsesVsockDialerAndRejectsRedirect(t *testing.T) {
	provider := HTTPProvider{Dialer: pipeDialer{dial: func() (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer func() { _ = server.Close() }()
			request, _ := http.ReadRequest(bufio.NewReader(server))
			if request.URL.Path != "/healthz" {
				t.Errorf("path = %q", request.URL.Path)
			}
			_, _ = server.Write([]byte("HTTP/1.1 302 Found\r\nLocation: /ok\r\nX-VM-Probe-Detail: deployment failed at agent enrollment\r\nContent-Length: 8\r\n\r\nredirect"))
		}()
		return client, nil
	}}}
	spec := domain.ProbeSpec{Provider: "http", Method: "GET", Port: 8080, Path: "/healthz", SuccessStatuses: []int{200}}
	observation := provider.Check(t.Context(), domain.Machine{VsockCID: 42}, spec)
	if observation.Status != domain.ProbeUnhealthy || !strings.Contains(observation.Detail, "302") ||
		!strings.Contains(observation.Detail, "deployment failed at agent enrollment") {
		t.Fatalf("observation = %#v", observation)
	}
}

func TestSSHBannerProvider(t *testing.T) {
	provider := SSHProvider{Dialer: pipeDialer{dial: func() (net.Conn, error) {
		client, server := net.Pipe()
		go func() {
			defer func() { _ = server.Close() }()
			_, _ = server.Write([]byte("SSH-2.0-test\r\n"))
		}()
		return client, nil
	}}}
	observation := provider.Check(t.Context(), domain.Machine{VsockCID: 42}, domain.ProbeSpec{Timeout: domain.ProbeDuration(time.Second)})
	if observation.Status != domain.ProbeHealthy {
		t.Fatalf("observation = %#v", observation)
	}
}

func TestSSHCommandProviderUsesSemanticClient(t *testing.T) {
	ssh := sshdry.New()
	provider := SSHProvider{
		StateDir: t.TempDir(), SSH: ssh,
		Executable: func() (string, error) { return "/opt/vm tools/vm", nil },
	}
	machine := domain.Machine{ID: "abcdef", VsockCID: 42, SSHUser: "ubuntu"}
	spec := domain.ProbeSpec{Command: []string{"test", "-f", "/run/ready"}}
	observation := provider.Check(t.Context(), machine, spec)
	if observation.Status != domain.ProbeHealthy {
		t.Fatalf("observation = %#v", observation)
	}
	actions := ssh.Actions()
	if len(actions) != 1 || actions[0].Operation != toolssh.OperationRun {
		t.Fatalf("actions = %#v", actions)
	}
	request := actions[0].Request
	if request.VMExecutable != "/opt/vm tools/vm" || request.MachineID != "abcdef" || request.VsockCID != 42 || request.User != "ubuntu" || len(request.Command) != 3 {
		t.Fatalf("request = %#v", request)
	}
}

func TestSSHCommandProviderClassifiesRemoteExit(t *testing.T) {
	ssh := sshdry.New()
	ssh.AddOutcome(sshdry.Outcome{Operation: toolssh.OperationRun, Result: toolssh.Result{ExitCode: 7}})
	provider := SSHProvider{
		StateDir: t.TempDir(), SSH: ssh,
		Executable: func() (string, error) { return "/usr/bin/vm", nil },
	}
	observation := provider.Check(t.Context(), domain.Machine{ID: "abcdef", VsockCID: 42, SSHUser: "vm"}, domain.ProbeSpec{Command: []string{"false"}})
	if observation.Status != domain.ProbeUnhealthy || observation.ExitCode == nil || *observation.ExitCode != 7 || observation.Detail != "command exited with status 7" {
		t.Fatalf("observation = %#v", observation)
	}
}

func TestSSHCommandProviderClassifiesLocalClientFailure(t *testing.T) {
	ssh := sshdry.New()
	ssh.AddFault(sshdry.Fault{Operation: toolssh.OperationRun, Err: toolssh.ErrNotInstalled})
	provider := SSHProvider{
		StateDir: t.TempDir(), SSH: ssh,
		Executable: func() (string, error) { return "/usr/bin/vm", nil },
	}
	observation := provider.Check(t.Context(), domain.Machine{ID: "abcdef", VsockCID: 42, SSHUser: "vm"}, domain.ProbeSpec{Command: []string{"true"}})
	if observation.Status != domain.ProbeUnavailable || observation.Detail != "SSH client could not be started" {
		t.Fatalf("observation = %#v", observation)
	}
}

func TestCloudInitProviderReadsFragmentedCurrentStream(t *testing.T) {
	path := filepath.Join(t.TempDir(), "serial.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	go func() {
		conn, acceptErr := listener.Accept()
		if acceptErr != nil {
			return
		}
		defer func() { _ = conn.Close() }()
		_, _ = conn.Write([]byte("boot text VM-CLOUD-"))
		_, _ = conn.Write([]byte("INIT/1 READY\n"))
	}()
	machine := domain.Machine{Runtime: &domain.Runtime{SerialPath: path}}
	spec := domain.ProbeSpec{SuccessMarker: "VM-CLOUD-INIT/1 READY", FailureMarker: "VM-CLOUD-INIT/1 ERROR"}
	observation := (CloudInitProvider{}).Check(t.Context(), machine, spec)
	if observation.Status != domain.ProbeHealthy {
		t.Fatalf("observation = %#v", observation)
	}
}

func TestCloudInitProviderReadsDurableSerialLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "serial.log")
	if err := os.WriteFile(path, []byte("boot text VM-CLOUD-INIT/1 READY\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	machine := domain.Machine{Runtime: &domain.Runtime{SerialPath: path}}
	spec := domain.ProbeSpec{SuccessMarker: "VM-CLOUD-INIT/1 READY", FailureMarker: "VM-CLOUD-INIT/1 ERROR"}
	observation := (CloudInitProvider{}).Check(t.Context(), machine, spec)
	if observation.Status != domain.ProbeHealthy {
		t.Fatalf("observation = %#v", observation)
	}
}

func TestCloudInitProviderFollowsGrowingSerialLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "serial.log")
	if err := os.WriteFile(path, []byte("booting\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	go func() {
		time.Sleep(10 * time.Millisecond)
		file, err := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
		if err != nil {
			return
		}
		_, _ = file.WriteString("VM-CLOUD-INIT/1 READY\n")
		_ = file.Close()
	}()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	machine := domain.Machine{Runtime: &domain.Runtime{SerialPath: path}}
	spec := domain.ProbeSpec{SuccessMarker: "VM-CLOUD-INIT/1 READY", FailureMarker: "VM-CLOUD-INIT/1 ERROR"}
	observation := (CloudInitProvider{PollInterval: time.Millisecond}).Check(ctx, machine, spec)
	if observation.Status != domain.ProbeHealthy {
		t.Fatalf("observation = %#v", observation)
	}
}

func TestGuestAgentExecReportsCappedNonzeroOutput(t *testing.T) {
	path := filepath.Join(t.TempDir(), "qga.sock")
	listener, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = listener.Close() }()
	go serveFakeAgent(listener, strings.Repeat("failure", 1000))
	provider := GuestAgentProvider{PollInterval: time.Millisecond}
	machine := domain.Machine{Runtime: &domain.Runtime{GuestAgentPath: path}}
	spec := domain.ProbeSpec{Command: []string{"/bin/false"}}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	observation := provider.Check(ctx, machine, spec)
	if observation.Status != domain.ProbeUnhealthy || observation.ExitCode == nil || *observation.ExitCode != 7 || len(observation.Detail) > maxDetail {
		t.Fatalf("observation = %#v", observation)
	}
}

func serveFakeAgent(listener net.Listener, output string) {
	conn, err := listener.Accept()
	if err != nil {
		return
	}
	defer func() { _ = conn.Close() }()
	reader := bufio.NewReader(conn)
	_, _ = reader.ReadByte()
	_, _ = reader.ReadBytes('\n')
	_, _ = conn.Write([]byte("stale response\n\xff{\"return\":1}\n"))
	responses := []any{
		map[string]any{"return": map[string]any{"supported_commands": []map[string]any{{"name": "guest-exec", "enabled": true}, {"name": "guest-exec-status", "enabled": true}}}},
		map[string]any{"return": map[string]any{"pid": 99}},
		map[string]any{"return": map[string]any{"exited": true, "exitcode": 7, "err-data": base64.StdEncoding.EncodeToString([]byte(output))}},
	}
	for _, response := range responses {
		if _, err := reader.ReadBytes('\n'); err != nil {
			return
		}
		data, _ := json.Marshal(response)
		_, _ = conn.Write(append(data, '\n'))
	}
}

func TestHTTPTransportFailureIsUnhealthy(t *testing.T) {
	provider := HTTPProvider{Dialer: pipeDialer{dial: func() (net.Conn, error) { return nil, errors.New("refused") }}}
	observation := provider.Check(t.Context(), domain.Machine{}, domain.ProbeSpec{Method: "GET", Path: "/", Port: 80})
	if observation.Status != domain.ProbeUnhealthy {
		t.Fatalf("observation = %#v", observation)
	}
}

func TestCloudInitWithoutCurrentRuntimeIsUnavailable(t *testing.T) {
	observation := (CloudInitProvider{}).Check(t.Context(), domain.Machine{}, domain.ProbeSpec{})
	if observation.Status != domain.ProbeUnavailable {
		t.Fatalf("observation = %#v", observation)
	}
}

func TestProbeDetailsDoNotExposeHostErrors(t *testing.T) {
	t.Run("ssh identity path", func(t *testing.T) {
		statePath := filepath.Join(t.TempDir(), "not-a-directory")
		if err := os.WriteFile(statePath, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		observation := (SSHProvider{StateDir: statePath}).Check(t.Context(), domain.Machine{}, domain.ProbeSpec{Command: []string{"true"}})
		if observation.Detail != "managed SSH identity is unavailable" || strings.Contains(observation.Detail, statePath) {
			t.Fatalf("observation = %#v", observation)
		}
	})

	t.Run("invalid HTTP request", func(t *testing.T) {
		observation := (HTTPProvider{}).Check(t.Context(), domain.Machine{}, domain.ProbeSpec{Method: "bad\nmethod", Path: "/"})
		if observation.Detail != "HTTP probe request is invalid" {
			t.Fatalf("observation = %#v", observation)
		}
	})

	t.Run("cloud-init socket path", func(t *testing.T) {
		secretPath := filepath.Join(t.TempDir(), "private-serial.sock")
		machine := domain.Machine{Runtime: &domain.Runtime{SerialPath: secretPath}}
		observation := (CloudInitProvider{}).Check(t.Context(), machine, domain.ProbeSpec{})
		if observation.Detail != "connection unavailable" || strings.Contains(observation.Detail, secretPath) {
			t.Fatalf("observation = %#v", observation)
		}
	})
}
