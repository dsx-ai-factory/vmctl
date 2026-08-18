package qemu

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/awrenn/vm/internal/subprocess"
)

type Runner interface {
	Run(context.Context, string, []*os.File, ...string) error
}

type Monitor interface {
	Execute(context.Context, string, string) error
	HumanMonitorCommand(context.Context, string, string) (string, error)
}

type Process interface {
	Alive(string) bool
	Wait(context.Context, string) error
}

type Live struct {
	RuntimeDir string
	Runner     Runner
	Monitor    Monitor
	Process    Process
	Now        func() time.Time
}

var _ Client = (*Live)(nil)

func NewLive(runtimeDir string) *Live {
	return &Live{RuntimeDir: runtimeDir, Runner: execRunner{}, Monitor: newMonitor(), Process: osProcess{}, Now: time.Now}
}

type execRunner struct{}

func (execRunner) Run(ctx context.Context, name string, files []*os.File, args ...string) error {
	return subprocess.Run(ctx, subprocess.Spec{Operation: "qemu start", Executable: name, Arguments: args, ExtraFiles: files})
}

func (c *Live) Start(ctx context.Context, request StartRequest) (Runtime, error) {
	directory := filepath.Join(c.RuntimeDir, request.ID)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return Runtime{}, &PathError{Operation: PathCreateRuntimeDirectory, Path: directory, Cause: err}
	}
	now := time.Now
	if c.Now != nil {
		now = c.Now
	}
	runtime := Runtime{
		PIDFile: filepath.Join(directory, "qemu.pid"), QMPPath: filepath.Join(directory, "qmp.sock"),
		LogPath: filepath.Join(directory, "qemu.log"), BootID: strconv.FormatInt(now().UTC().UnixNano(), 36),
	}
	for _, stale := range []struct {
		artifact string
		path     string
	}{{"PID file", runtime.PIDFile}, {"QMP socket", runtime.QMPPath}} {
		if err := os.Remove(stale.path); err != nil && !os.IsNotExist(err) {
			return Runtime{}, &PathError{Operation: PathRemoveRuntimeArtifact, Artifact: stale.artifact, Path: stale.path, Cause: err}
		}
	}
	if request.GuestAgent {
		runtime.GuestAgentPath = filepath.Join(directory, "guest-agent.sock")
		if err := os.Remove(runtime.GuestAgentPath); err != nil && !os.IsNotExist(err) {
			return Runtime{}, &PathError{Operation: PathRemoveRuntimeArtifact, Artifact: "guest agent socket", Path: runtime.GuestAgentPath, Cause: err}
		}
	}
	if request.CloudInitSerial {
		runtime.SerialPath = filepath.Join(directory, "cloud-init.sock")
		if err := os.Remove(runtime.SerialPath); err != nil && !os.IsNotExist(err) {
			return Runtime{}, &PathError{Operation: PathRemoveRuntimeArtifact, Artifact: "cloud-init serial socket", Path: runtime.SerialPath, Cause: err}
		}
	}
	executable, arguments, err := command(request, runtime)
	if err != nil {
		return Runtime{}, err
	}
	files := make([]*os.File, 0, len(request.NICs))
	for _, nic := range request.NICs {
		if nic.File != nil {
			files = append(files, nic.File)
		}
	}
	runner := c.Runner
	if runner == nil {
		runner = execRunner{}
	}
	process := c.Process
	if process == nil {
		process = osProcess{}
	}
	startError := func(cause error) error {
		return &StartError{Executable: executable, LogPath: runtime.LogPath, Missing: errors.Is(cause, exec.ErrNotFound) || errors.Is(cause, os.ErrNotExist), Cause: cause}
	}
	if !request.WaitForCloudInit || runtime.SerialPath == "" {
		if err := runner.Run(ctx, executable, files, arguments...); err != nil {
			if process.Alive(runtime.PIDFile) {
				return runtime, nil
			}
			return Runtime{}, startError(err)
		}
		return runtime, nil
	}
	runErr := make(chan error, 1)
	go func() { runErr <- runner.Run(ctx, executable, files, arguments...) }()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		if _, err := os.Stat(runtime.SerialPath); err == nil {
			return runtime, nil
		}
		select {
		case err := <-runErr:
			if err == nil {
				err = errors.New("QEMU startup ended before the cloud-init socket appeared")
			}
			return Runtime{}, startError(err)
		case <-ctx.Done():
			return Runtime{}, startError(ctx.Err())
		case <-ticker.C:
		}
	}
}

func (c *Live) Stop(ctx context.Context, target Target) error {
	if err := c.control(ctx, target, "request shutdown", "system_powerdown"); err != nil {
		return err
	}
	if err := c.process().Wait(ctx, target.Runtime.PIDFile); err != nil {
		return &WaitError{Mode: "graceful", PIDFile: target.Runtime.PIDFile, Cause: err}
	}
	return nil
}

func (c *Live) Kill(ctx context.Context, target Target) error {
	if err := c.control(ctx, target, "force stop", "quit"); err != nil {
		return err
	}
	if err := c.process().Wait(ctx, target.Runtime.PIDFile); err != nil {
		return &WaitError{Mode: "forced", PIDFile: target.Runtime.PIDFile, Cause: err}
	}
	return nil
}

func (c *Live) Pause(ctx context.Context, target Target) error {
	return c.control(ctx, target, "freeze", "stop")
}

func (c *Live) Resume(ctx context.Context, target Target) error {
	return c.control(ctx, target, "resume", "cont")
}

func (c *Live) control(ctx context.Context, target Target, operation, command string) error {
	if err := c.monitor().Execute(ctx, target.Runtime.QMPPath, command); err != nil {
		return &ControlError{Operation: operation, Socket: target.Runtime.QMPPath, Cause: err}
	}
	return nil
}

func (c *Live) PublishPort(ctx context.Context, target Target, forward PortForward) error {
	command := fmt.Sprintf("hostfwd_add egress %s:%s:%d-:%d", forward.Protocol, forward.ListenAddress, forward.HostPort, forward.GuestPort)
	output, err := c.monitor().HumanMonitorCommand(ctx, target.Runtime.QMPPath, command)
	if err != nil {
		return &ControlError{Operation: "publish port", Socket: target.Runtime.QMPPath, Cause: err}
	}
	if strings.TrimSpace(output) != "" {
		return &ForwardError{Operation: "publish", Forward: forward, Output: strings.TrimSpace(output), Cause: errors.New("QEMU rejected port publication")}
	}
	return nil
}

func (c *Live) UnpublishPort(ctx context.Context, target Target, forward PortForward) error {
	command := fmt.Sprintf("hostfwd_remove egress %s:%s:%d", forward.Protocol, forward.ListenAddress, forward.HostPort)
	output, err := c.monitor().HumanMonitorCommand(ctx, target.Runtime.QMPPath, command)
	if err != nil {
		return &ControlError{Operation: "remove port publication", Socket: target.Runtime.QMPPath, Cause: err}
	}
	normalized := strings.ToLower(strings.TrimSpace(output))
	if normalized != "" && !strings.Contains(normalized, "removed") {
		return &ForwardError{Operation: "unpublish", Forward: forward, Output: strings.TrimSpace(output), Cause: errors.New("QEMU rejected port publication removal")}
	}
	return nil
}

func (c *Live) Observe(_ context.Context, target Target) (Observation, error) {
	if c.process().Alive(target.Runtime.PIDFile) {
		return Observation{State: RuntimeRunning}, nil
	}
	return Observation{State: RuntimeStopped}, nil
}

func (c *Live) monitor() Monitor {
	if c.Monitor != nil {
		return c.Monitor
	}
	return newMonitor()
}

func (c *Live) process() Process {
	if c.Process != nil {
		return c.Process
	}
	return osProcess{}
}
