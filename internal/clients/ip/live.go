// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package ip

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/nvidia-dev/vmctl/internal/action"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	runtimeprocess "github.com/nvidia-dev/vmctl/internal/reconcile/process"
	"github.com/nvidia-dev/vmctl/internal/subprocess"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

type commandRunner interface {
	Run(context.Context, subprocess.Spec) error
	Output(context.Context, subprocess.Spec) ([]byte, error)
}

type liveRunner struct{}

func (liveRunner) Run(ctx context.Context, spec subprocess.Spec) error {
	return subprocess.Run(ctx, spec)
}
func (liveRunner) Output(ctx context.Context, spec subprocess.Spec) ([]byte, error) {
	return subprocess.Output(ctx, spec)
}

type Live struct {
	runner               commandRunner
	enter                func(context.Context, int) (int, func() error, error)
	processAliveByID     func(int) (bool, error)
	inspectProcess       func(int) (runtimeprocess.Identity, error)
	namespaceStopTimeout time.Duration
}

var _ Client = (*Live)(nil)

func NewLive(configs ...vmdconfig.VMDConfig) *Live {
	config := vmdconfig.Default()
	if len(configs) > 0 && configs[0] != (vmdconfig.VMDConfig{}) {
		config = configs[0]
	}
	return &Live{runner: liveRunner{}, inspectProcess: runtimeprocess.Live().Identity, namespaceStopTimeout: config.NetworkNamespaceStopTimeout}
}

type namespaceProcess interface {
	PID() int
	Wait() error
	Kill() error
}

type localNamespaceProcess struct{ command *exec.Cmd }

func (p localNamespaceProcess) PID() int    { return p.command.Process.Pid }
func (p localNamespaceProcess) Wait() error { return p.command.Wait() }
func (p localNamespaceProcess) Kill() error { return p.command.Process.Kill() }

func (c *Live) StartNamespace(ctx context.Context, owner string) (int, error) {
	hostNamespace, err := os.Readlink("/proc/self/ns/net")
	if err != nil {
		return 0, fmt.Errorf("inspect host network namespace: %w", err)
	}
	executable, err := os.Executable()
	if err != nil {
		return 0, fmt.Errorf("resolve vm executable for network namespace: %w", err)
	}
	arguments := []string{"--user", "--map-root-user", "--net", "--", executable, "_network-anchor", owner}
	credential, _, err := invokingUserCredential()
	if err != nil {
		return 0, &StartError{Executable: "unshare", Cause: err}
	}
	started := false
	var process namespaceProcess
	if err := action.Do(ctx, "start network namespace anchor", func() error {
		command := exec.Command("unshare", arguments...) // #nosec G204 -- executable and arguments are fixed and passed without a shell
		command.SysProcAttr = &syscall.SysProcAttr{Setsid: true, Credential: credential}
		startErr := command.Start()
		if startErr == nil {
			process = localNamespaceProcess{command: command}
		}
		started = startErr == nil
		return startErr
	}); err != nil {
		if started {
			stopErr := action.Do(context.WithoutCancel(ctx), "stop unacknowledged network namespace anchor", func() error {
				killErr := process.Kill()
				waitErr := process.Wait()
				var exitErr *exec.ExitError
				if errors.As(waitErr, &exitErr) {
					waitErr = nil
				}
				return errors.Join(killErr, waitErr)
			})
			err = errors.Join(err, stopErr)
		}
		return 0, &StartError{
			Executable: "unshare",
			Missing:    errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist),
			Cause:      err,
		}
	}
	pid := process.PID()
	waitResult := make(chan error, 1)
	go func() { waitResult <- process.Wait() }()

	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		alive, aliveErr := processAlive(pid)
		if aliveErr != nil {
			return 0, &StartError{Executable: "unshare", Cause: aliveErr}
		}
		if !alive {
			return 0, &StartError{Executable: "unshare", Policy: true, Cause: errors.New("blocked by host security policy")}
		}
		targetNamespace, readErr := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", pid))
		if readErr == nil && targetNamespace != hostNamespace {
			return pid, nil
		}
		select {
		case <-ctx.Done():
			killErr := action.Do(context.WithoutCancel(ctx), "stop canceled network namespace anchor", func() error {
				return syscall.Kill(pid, syscall.SIGTERM)
			})
			return 0, namespaceStartCancellationError("unshare", ctx.Err(), killErr)
		case waitErr := <-waitResult:
			return 0, &StartError{Executable: "unshare", Policy: true, Cause: waitErr}
		case <-ticker.C:
		}
	}
}

func namespaceStartCancellationError(executable string, contextErr, killErr error) error {
	if errors.Is(killErr, syscall.ESRCH) {
		killErr = nil
	}
	return &StartError{Executable: executable, Cause: errors.Join(contextErr, killErr)}
}

func invokingUserCredential() (*syscall.Credential, bool, error) {
	return parseInvokingUserCredential(os.Geteuid(), os.Getenv("SUDO_UID"), os.Getenv("SUDO_GID"))
}

func parseInvokingUserCredential(effectiveUID int, rawUID, rawGID string) (*syscall.Credential, bool, error) {
	if effectiveUID != 0 {
		return nil, false, nil
	}
	if rawUID == "" && rawGID == "" {
		return nil, false, nil
	}
	uid, uidErr := strconv.ParseUint(rawUID, 10, 32)
	gid, gidErr := strconv.ParseUint(rawGID, 10, 32)
	if uidErr != nil || gidErr != nil || uid == 0 {
		cause := errors.Join(uidErr, gidErr)
		if cause == nil {
			cause = errors.New("sudo identity values are out of range")
		}
		return nil, false, fmt.Errorf("parse SUDO_UID %q and SUDO_GID %q: %w", rawUID, rawGID, cause)
	}
	// ParseUint's 32-bit limit proves both conversions are in range.
	return &syscall.Credential{Uid: uint32(uid), Gid: uint32(gid)}, true, nil // #nosec G115 -- values were parsed with a 32-bit limit
}

func (c *Live) StopNamespace(ctx context.Context, pid int) error {
	if pid < 1 {
		return nil
	}
	var identity runtimeprocess.Identity
	if c.inspectProcess != nil {
		observed, err := c.inspectProcess(pid)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return &NamespaceError{Operation: OperationStopNamespace, PID: pid, Cause: fmt.Errorf("inspect network namespace process identity: %w", err)}
		}
		identity = observed
	}
	err := action.Do(ctx, "stop network namespace anchor", func() error {
		return syscall.Kill(pid, syscall.SIGTERM)
	})
	if err != nil && !errors.Is(err, syscall.ESRCH) {
		return &NamespaceError{Operation: OperationStopNamespace, PID: pid, Cause: err}
	}
	if err != nil || !identity.Complete() {
		return nil
	}
	if err := c.waitForNamespaceExit(ctx, identity); err != nil {
		return &NamespaceError{Operation: OperationStopNamespace, PID: pid, Cause: err}
	}
	return nil
}

func (c *Live) waitForNamespaceExit(ctx context.Context, expected runtimeprocess.Identity) error {
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	timeoutDuration := c.namespaceStopTimeout
	if timeoutDuration <= 0 {
		timeoutDuration = vmdconfig.Default().NetworkNamespaceStopTimeout
	}
	timeout := time.NewTimer(timeoutDuration)
	defer timeout.Stop()
	for {
		observed, err := c.inspectProcess(expected.PID)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return fmt.Errorf("wait for network namespace process exit: %w", err)
		}
		if observed.StartTime != expected.StartTime || observed.HostBootID != expected.HostBootID || observed.State == 'Z' || observed.State == 'X' || observed.State == 'x' {
			return nil
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("wait for network namespace process exit: %w", ctx.Err())
		case <-timeout.C:
			return &diagnostic.Error{
				Code: diagnostic.CodeTimeout, Summary: "network namespace process termination timed out",
				Fields: []diagnostic.Field{
					{Label: "process PID", Value: strconv.Itoa(expected.PID)},
					{Label: "configured timeout", Value: timeoutDuration.String()},
				},
				Cause: context.DeadlineExceeded,
			}
		case <-ticker.C:
		}
	}
}

func (c *Live) namespaceProcessAlive(pid int) (bool, error) {
	if c.processAliveByID != nil {
		return c.processAliveByID(pid)
	}
	return processAlive(pid)
}

func (c *Live) ObserveNamespace(pid int, owner string) (NamespaceObservation, error) {
	alive, err := c.namespaceProcessAlive(pid)
	if err != nil {
		return NamespaceObservation{}, fmt.Errorf("inspect network namespace process %d: %w", pid, err)
	}
	observation := NamespaceObservation{Alive: alive, Owned: alive && owner == ""}
	if !alive {
		return observation, nil
	}
	if c.inspectProcess != nil {
		identity, inspectErr := c.inspectProcess(pid)
		if inspectErr != nil {
			if errors.Is(inspectErr, os.ErrNotExist) {
				return NamespaceObservation{}, nil
			}
			return observation, fmt.Errorf("inspect network namespace process identity: %w", inspectErr)
		}
		if identity.State == 'Z' || identity.State == 'X' || identity.State == 'x' {
			return NamespaceObservation{}, nil
		}
		observation.ProcessStartTime = identity.StartTime
		observation.HostBootID = identity.HostBootID
	}
	if owner == "" {
		return observation, nil
	}
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/cmdline", pid))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return NamespaceObservation{}, nil
		}
		return observation, fmt.Errorf("inspect network namespace owner: %w", err)
	}
	observation.Owned = namespaceCommandOwned(data, owner)
	return observation, nil
}

func namespaceCommandOwned(commandLine []byte, owner string) bool {
	arguments := bytes.Split(bytes.TrimSuffix(commandLine, []byte{0}), []byte{0})
	for index := 0; index+1 < len(arguments); index++ {
		if string(arguments[index]) == "_network-anchor" && string(arguments[index+1]) == owner {
			return true
		}
	}
	return false
}

func processAlive(pid int) (bool, error) {
	if pid < 1 {
		return false, nil
	}
	err := syscall.Kill(pid, 0)
	if err == nil || errors.Is(err, syscall.EPERM) {
		return true, nil
	}
	if errors.Is(err, syscall.ESRCH) {
		return false, nil
	}
	return false, err
}

func (c *Live) EnsureBridge(ctx context.Context, pid int, bridge Bridge) error {
	const script = `
if ! ip link show dev "$1" >/dev/null 2>&1; then
    ip link add "$1" type bridge
fi
ip link set dev "$1" mtu "$2" up
`
	return c.inNamespace(ctx, pid, "configure network bridge", "sh", "-eu", "-c", script, "sh", bridge.Name, strconv.Itoa(bridge.MTU))
}

func (c *Live) DeleteBridge(ctx context.Context, pid int, name string) error {
	return c.deleteNamespaceLink(ctx, pid, name, "delete network bridge")
}

func (c *Live) EnsureTap(ctx context.Context, pid int, tap Tap) error {
	const script = `
if ! ip link show dev "$2" >/dev/null 2>&1; then
    ip tuntap add dev "$2" mode tap
fi
ip link set dev "$2" mtu "$3" master "$1" up
`
	return c.inNamespace(ctx, pid, "configure TAP interface", "sh", "-eu", "-c", script, "sh", tap.Bridge, tap.Name, strconv.Itoa(tap.MTU))
}

func (c *Live) DeleteTap(ctx context.Context, pid int, name string) error {
	return c.deleteNamespaceLink(ctx, pid, name, "delete TAP interface")
}

func (c *Live) ObserveTap(ctx context.Context, pid int, owner, name string) (TapObservation, error) {
	namespace, err := c.ObserveNamespace(pid, owner)
	if err != nil {
		return TapObservation{}, err
	}
	observation := TapObservation{NamespaceAlive: namespace.Alive, NamespaceOwned: namespace.Owned}
	if !namespace.Alive || !namespace.Owned {
		return observation, nil
	}
	const script = `
if ! ip link show dev "$1" >/dev/null 2>&1; then
    exit 3
fi
`
	arguments := []string{"--target", strconv.Itoa(pid)}
	if os.Geteuid() != 0 {
		arguments = append(arguments, "--user", "--preserve-credentials")
	}
	arguments = append(arguments, "--net", "--", "sh", "-c", script, "sh", name)
	err = c.commandRunner().Run(ctx, subprocess.Spec{Operation: DescribeOperation(OperationObserveTap), Executable: "nsenter", Arguments: arguments})
	if err == nil {
		observation.Present = true
		return observation, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) && exit.ExitCode() == 3 {
		return observation, nil
	}
	return TapObservation{}, err
}

func (c *Live) deleteNamespaceLink(ctx context.Context, pid int, name, operation string) error {
	const script = `
if ip link show dev "$1" >/dev/null 2>&1; then
    ip link delete "$1"
fi
`
	return c.inNamespace(ctx, pid, operation, "sh", "-eu", "-c", script, "sh", name)
}

func (c *Live) inNamespace(ctx context.Context, pid int, operation, command string, args ...string) error {
	arguments := []string{"--target", strconv.Itoa(pid)}
	if os.Geteuid() != 0 {
		arguments = append(arguments, "--user", "--preserve-credentials")
	}
	arguments = append(arguments, "--net", "--", command)
	arguments = append(arguments, args...)
	return action.Do(ctx, operation, func() error {
		return c.commandRunner().Run(ctx, subprocess.Spec{Operation: operation, Executable: "nsenter", Arguments: arguments})
	})
}

func (c *Live) ObserveExport(ctx context.Context, pid int, export Export) (ExportObservation, error) {
	host, hostExists, err := hostLink(export.HostInterface)
	if err != nil {
		return ExportObservation{}, fmt.Errorf("inspect host veth %q: %w", export.HostInterface, err)
	}
	if hostExists && (!strings.EqualFold(host.mac, export.HostMAC) || host.mtu != export.MTU ||
		(host.alias != "" && host.alias != export.Alias)) {
		return ExportObservation{State: ExportConflict}, nil
	}
	hostOwned := hostExists && (host.alias == "" || host.alias == export.Alias)
	networkExists, identityMatches := false, false
	observation, err := c.ObserveNamespace(pid, "")
	if err != nil {
		return ExportObservation{}, err
	}
	if observation.Alive {
		networkExists, identityMatches, err = c.namespaceLinkState(ctx, pid, export.NetworkInterface, export.Alias)
		if err != nil {
			if os.Geteuid() != 0 && isPermissionError(err) {
				if hostExists {
					return ExportObservation{State: ExportPresent, InspectionLimited: true, Owned: hostOwned}, nil
				}
				return ExportObservation{State: ExportAbsent, InspectionLimited: true}, nil
			}
			return ExportObservation{}, fmt.Errorf("inspect VM-side veth %q: %w", export.NetworkInterface, err)
		}
		if networkExists && !identityMatches {
			return ExportObservation{State: ExportConflict}, nil
		}
	}
	switch {
	case hostExists && networkExists:
		return ExportObservation{State: ExportPresent, Owned: hostOwned && identityMatches}, nil
	case !hostExists && networkExists:
		return ExportObservation{State: ExportAttached, Owned: identityMatches}, nil
	case !hostExists && !networkExists:
		return ExportObservation{State: ExportAbsent}, nil
	default:
		return ExportObservation{State: ExportPartial, Owned: hostOwned}, nil
	}
}

type linkState struct {
	mac   string
	mtu   int
	alias string
}

func hostLink(name string) (linkState, bool, error) {
	link, err := net.InterfaceByName(name)
	if err != nil {
		if missingHostLinkError(err) {
			return linkState{}, false, nil
		}
		return linkState{}, false, err
	}
	alias, err := os.ReadFile(filepath.Join("/sys/class/net", name, "ifalias")) // #nosec G304 -- name was accepted by net.InterfaceByName and the path is fixed in sysfs
	if err != nil {
		return linkState{}, false, err
	}
	return linkState{mac: link.HardwareAddr.String(), mtu: link.MTU, alias: strings.TrimSpace(string(alias))}, true, nil
}

func missingHostLinkError(err error) bool {
	return errors.Is(err, syscall.ENODEV) || errors.Is(err, os.ErrNotExist) ||
		strings.Contains(strings.ToLower(err.Error()), "no such network interface")
}

func (c *Live) namespaceLinkState(ctx context.Context, pid int, name, alias string) (bool, bool, error) {
	const script = `
if ! ip link show dev "$1" >/dev/null 2>&1; then
    exit 3
fi
details="$(ip -details link show dev "$1")"
case "$details" in
    *"alias $2"*) exit 0 ;;
    *) exit 4 ;;
esac
`
	arguments := []string{"--target", strconv.Itoa(pid)}
	if os.Geteuid() != 0 {
		arguments = append(arguments, "--user", "--preserve-credentials")
	}
	arguments = append(arguments, "--net", "--", "sh", "-c", script, "sh", name, alias)
	err := c.commandRunner().Run(ctx, subprocess.Spec{Operation: "inspect network export", Executable: "nsenter", Arguments: arguments})
	if err == nil {
		return true, true, nil
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		switch exit.ExitCode() {
		case 3:
			return false, false, nil
		case 4:
			return true, false, nil
		}
	}
	return false, false, err
}

func (c *Live) PublishExport(ctx context.Context, pid int, export Export) (returnErr error) {
	runner := c.commandRunner()
	rollbackExport := func(ctx context.Context) error {
		return action.Do(ctx, DescribeExportRollback, func() error {
			return runner.Run(ctx, subprocess.Spec{Operation: "rollback network export", Executable: "ip", Arguments: []string{"link", "delete", export.HostInterface}})
		})
	}
	created := false
	err := action.Do(ctx, DescribeExportCreateVeth, func() error {
		runErr := runner.Run(ctx, subprocess.Spec{Operation: "create network export", Executable: "ip", Arguments: []string{
			"link", "add", "name", export.HostInterface, "address", export.HostMAC, "mtu", strconv.Itoa(export.MTU),
			"type", "veth", "peer", "name", export.NetworkInterface,
		}})
		created = runErr == nil
		return runErr
	})
	if err != nil {
		if created {
			if rollbackErr := rollbackExport(context.WithoutCancel(ctx)); rollbackErr != nil {
				return diagnostic.WithRelated(err, fmt.Errorf("rollback network export: %w", rollbackErr))
			}
		}
		return err
	}
	rollback := true
	defer func() {
		if rollback {
			if err := rollbackExport(context.WithoutCancel(ctx)); err != nil {
				returnErr = diagnostic.WithRelated(returnErr, fmt.Errorf("rollback network export: %w", err))
			}
		}
	}()
	enter := c.enter
	if enter == nil {
		enter = enterNamespace
	}
	type namespaceEntry struct {
		pid     int
		cleanup func() error
	}
	entry, err := action.DoValue(ctx, DescribeExportEnterNamespace, func() (namespaceEntry, error) {
		entryPID, cleanup, enterErr := enter(ctx, pid)
		return namespaceEntry{pid: entryPID, cleanup: cleanup}, enterErr
	})
	if err != nil {
		if entry.cleanup != nil {
			cleanup := onceError(entry.cleanup)
			cleanupErr := action.Do(context.WithoutCancel(ctx), DescribeExportLeaveNamespace, cleanup)
			if cleanupErr != nil {
				if retryErr := action.Do(context.WithoutCancel(ctx), DescribeExportLeaveNamespace, cleanup); retryErr != nil && !errors.Is(cleanupErr, retryErr) {
					cleanupErr = errors.Join(cleanupErr, retryErr)
				}
			}
			return errors.Join(err, namespaceEntryCleanupError(cleanupErr))
		}
		return err
	}
	entryPID, cleanup := entry.pid, entry.cleanup
	cleanup = onceError(cleanup)
	cleaned := false
	defer func() {
		if !cleaned {
			cleanupErr := action.Do(context.WithoutCancel(ctx), DescribeExportLeaveNamespace, cleanup)
			if cleanupErr != nil && !errors.Is(returnErr, cleanupErr) {
				returnErr = diagnostic.WithRelated(returnErr, namespaceEntryCleanupError(cleanupErr))
			}
		}
	}()
	commands := []struct {
		action string
		spec   subprocess.Spec
	}{
		{action: DescribeExportIdentifyHost, spec: subprocess.Spec{Operation: "identify host network export", Executable: "ip", Arguments: []string{"link", "set", "dev", export.HostInterface, "alias", export.Alias}}},
		{action: DescribeExportMovePeer, spec: subprocess.Spec{Operation: "move network export peer", Executable: "ip", Arguments: []string{"link", "set", "dev", export.NetworkInterface, "netns", strconv.Itoa(entryPID)}}},
	}
	for _, command := range commands {
		if err := action.Do(ctx, command.action, func() error { return runner.Run(ctx, command.spec) }); err != nil {
			return err
		}
	}
	if err := c.inNamespace(ctx, entryPID, DescribeExportIdentifyPeer, "ip", "link", "set", "dev", export.NetworkInterface, "alias", export.Alias); err != nil {
		return err
	}
	if err := c.inNamespace(ctx, entryPID, DescribeExportAttachPeer, "ip", "link", "set", "dev", export.NetworkInterface, "mtu", strconv.Itoa(export.MTU), "master", export.Bridge, "up"); err != nil {
		return err
	}
	if err := action.Do(ctx, DescribeExportEnableHost, func() error {
		return runner.Run(ctx, subprocess.Spec{Operation: "enable host network export", Executable: "ip", Arguments: []string{"link", "set", "dev", export.HostInterface, "up"}})
	}); err != nil {
		return err
	}
	if err := action.Do(ctx, DescribeExportLeaveNamespace, cleanup); err != nil {
		return namespaceEntryCleanupError(err)
	}
	cleaned = true
	rollback = false
	return nil
}

func onceError(effect func() error) func() error {
	var once sync.Once
	var result error
	return func() error {
		once.Do(func() { result = effect() })
		return result
	}
}

func namespaceEntryCleanupError(err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("stop temporary namespace entry process: %w", err)
}

func enterNamespace(ctx context.Context, pid int) (int, func() error, error) {
	networkPath := fmt.Sprintf("/proc/%d/ns/net", pid)
	target, err := os.Readlink(networkPath)
	if err != nil {
		return 0, nil, fmt.Errorf("inspect retained network namespace: %w", err)
	}
	command := exec.CommandContext(ctx, "nsenter", namespaceEntryArguments(pid, os.Geteuid())...) // #nosec G204 -- pid and effective UID select fixed nsenter arguments without a shell
	if err := command.Start(); err != nil {
		return 0, nil, err
	}
	done := make(chan error, 1)
	go func() {
		done <- command.Wait()
	}()
	cleanup := func() error {
		stopErr := command.Process.Signal(syscall.SIGTERM)
		select {
		case waitErr := <-done:
			return namespaceEntryWaitError(stopErr, waitErr)
		case <-time.After(time.Second):
			if errors.Is(stopErr, os.ErrProcessDone) {
				stopErr = nil
			}
			killErr := command.Process.Kill()
			if errors.Is(killErr, os.ErrProcessDone) {
				killErr = nil
			}
			return errors.Join(stopErr, killErr)
		}
	}
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		current, readErr := os.Readlink(fmt.Sprintf("/proc/%d/ns/net", command.Process.Pid))
		if readErr == nil && current == target {
			return command.Process.Pid, cleanup, nil
		}
		select {
		case <-ctx.Done():
			return 0, nil, errors.Join(ctx.Err(), cleanup())
		case waitErr := <-done:
			if waitErr == nil {
				waitErr = errors.New("process exited without entering the namespace")
			}
			return 0, nil, fmt.Errorf("namespace entry process exited: %w", waitErr)
		case <-ticker.C:
		}
	}
}

func namespaceEntryArguments(pid, effectiveUID int) []string {
	if effectiveUID != 0 {
		return []string{
			"--target", strconv.Itoa(pid), "--user", "--preserve-credentials",
			"--net", "--", "sleep", "infinity",
		}
	}
	return []string{"--net=/proc/" + strconv.Itoa(pid) + "/ns/net", "--", "sleep", "infinity"}
}

func namespaceEntryWaitError(stopErr, waitErr error) error {
	if errors.Is(stopErr, os.ErrProcessDone) {
		// The process exited before cleanup asked it to stop, so its Wait error
		// describes an unexpected failure rather than expected SIGTERM teardown.
		return waitErr
	}
	if stopErr != nil {
		return errors.Join(stopErr, waitErr)
	}
	// A successful SIGTERM normally makes Wait report signal termination; that
	// is an expected cleanup result, not a second failure.
	return nil
}

func (c *Live) HideExport(ctx context.Context, hostInterface string) error {
	return action.Do(ctx, "delete network export", func() error {
		return c.commandRunner().Run(ctx, subprocess.Spec{Operation: "delete network export", Executable: "ip", Arguments: []string{"link", "delete", hostInterface}})
	})
}

type hostLinkSnapshot struct {
	IfName   string   `json:"ifname"`
	IfAlias  string   `json:"ifalias"`
	LinkType string   `json:"link_type"`
	MTU      int      `json:"mtu"`
	Master   string   `json:"master"`
	Flags    []string `json:"flags"`
	LinkInfo struct {
		Kind string `json:"info_kind"`
	} `json:"linkinfo"`
	Addresses []struct {
		Family string `json:"family"`
		Local  string `json:"local"`
		Scope  string `json:"scope"`
	} `json:"addr_info"`
}

type hostRouteSnapshot struct {
	Destination string `json:"dst"`
	Device      string `json:"dev"`
}

func (c *Live) ObserveHostNetworkLink(ctx context.Context, link HostNetworkLink) (HostNetworkLinkObservation, error) {
	links, routes, err := c.hostNetworkSnapshot(ctx)
	if err != nil {
		return HostNetworkLinkObservation{}, &HostNetworkLinkError{Operation: "inspect host interfaces", Link: link.Bridge, Cause: err}
	}
	byName := make(map[string]hostLinkSnapshot, len(links))
	for _, current := range links {
		byName[current.IfName] = current
	}
	observation := HostNetworkLinkObservation{}
	target, targetExists := byName[link.ExternalInterface]
	if targetExists {
		observation.ExternalPresent = true
		observation.ExternalMaster = target.Master
	}
	export, exportExists := byName[link.ExportInterface]
	if exportExists {
		observation.ExportPresent = true
		observation.ExportMaster = export.Master
	}
	bridge, bridgeExists := byName[link.Bridge]
	if bridgeExists {
		observation.BridgePresent = true
		observation.BridgeOwned = bridge.IfAlias == link.Alias
	}
	for _, current := range links {
		if current.Master == link.Bridge && current.IfName != link.ExternalInterface && current.IfName != link.ExportInterface {
			observation.UnexpectedMembers = append(observation.UnexpectedMembers, current.IfName)
		}
	}
	sort.Strings(observation.UnexpectedMembers)

	switch {
	case !targetExists:
		observation.State, observation.Detail = HostNetworkLinkTargetMissing, "external interface is absent"
	case target.LinkType != "ether" || target.LinkInfo.Kind == "bridge" || target.LinkInfo.Kind == "bond":
		observation.State, observation.Detail = HostNetworkLinkConflict, "external interface is not an Ethernet endpoint"
	case target.MTU != link.MTU:
		observation.State, observation.Detail = HostNetworkLinkConflict, fmt.Sprintf("external interface MTU is %d; expected %d", target.MTU, link.MTU)
	case !hasLinkFlag(target.Flags, "UP"):
		observation.State, observation.Detail = HostNetworkLinkConflict, "external interface is down"
	case hostLinkHasL3(target, routes):
		observation.State, observation.Detail = HostNetworkLinkConflict, "external interface has an address or route"
	case target.Master != "" && target.Master != link.Bridge:
		observation.State, observation.Detail = HostNetworkLinkConflict, fmt.Sprintf("external interface is attached to master %s", target.Master)
	case !exportExists:
		observation.State, observation.Detail = HostNetworkLinkPartial, "network export interface is absent"
	case export.IfAlias != link.ExportAlias:
		observation.State, observation.Detail = HostNetworkLinkConflict, "network export ownership does not match"
	case export.MTU != link.MTU:
		observation.State, observation.Detail = HostNetworkLinkConflict, fmt.Sprintf("network export MTU is %d; expected %d", export.MTU, link.MTU)
	case export.Master != "" && export.Master != link.Bridge:
		observation.State, observation.Detail = HostNetworkLinkConflict, fmt.Sprintf("network export is attached to master %s", export.Master)
	case bridgeExists && (!observation.BridgeOwned || bridge.LinkInfo.Kind != "bridge" || bridge.MTU != link.MTU):
		observation.State, observation.Detail = HostNetworkLinkConflict, "bridge name is occupied by an incompatible or unowned interface"
	case len(observation.UnexpectedMembers) != 0:
		observation.State, observation.Detail = HostNetworkLinkConflict, "bridge has unexpected members: "+strings.Join(observation.UnexpectedMembers, ", ")
	case bridgeExists && target.Master == link.Bridge && export.Master == link.Bridge:
		observation.State = HostNetworkLinkReady
	case !bridgeExists && target.Master == "" && export.Master == "":
		observation.State = HostNetworkLinkAbsent
	default:
		observation.State, observation.Detail = HostNetworkLinkPartial, "owned bridge membership is incomplete"
	}
	return observation, nil
}

func (c *Live) EnsureHostNetworkLink(ctx context.Context, link HostNetworkLink) error {
	observed, err := c.ObserveHostNetworkLink(ctx, link)
	if err != nil {
		return err
	}
	if observed.State == HostNetworkLinkReady {
		return nil
	}
	if observed.State == HostNetworkLinkTargetMissing || observed.State == HostNetworkLinkConflict {
		return &HostNetworkLinkConflictError{Link: link.Bridge, Detail: observed.Detail}
	}
	runner := c.commandRunner()
	run := func(description string, arguments ...string) error {
		if err := action.Do(ctx, description, func() error {
			return runner.Run(ctx, subprocess.Spec{Operation: "configure host network link", Executable: "ip", Arguments: arguments})
		}); err != nil {
			return &HostNetworkLinkError{Operation: description, Link: link.Bridge, Cause: err}
		}
		return nil
	}
	if !observed.BridgePresent {
		const description = "create and identify host network link bridge"
		if err := action.Do(ctx, description, func() error {
			if err := runner.Run(ctx, subprocess.Spec{Operation: "create host network link bridge", Executable: "ip", Arguments: []string{"link", "add", "name", link.Bridge, "type", "bridge"}}); err != nil {
				return err
			}
			if err := runner.Run(ctx, subprocess.Spec{Operation: "identify host network link bridge", Executable: "ip", Arguments: []string{"link", "set", "dev", link.Bridge, "alias", link.Alias}}); err != nil {
				rollbackErr := runner.Run(context.WithoutCancel(ctx), subprocess.Spec{Operation: "rollback host network link bridge", Executable: "ip", Arguments: []string{"link", "delete", link.Bridge}})
				if rollbackErr != nil {
					return diagnostic.WithRelated(err, fmt.Errorf("rollback host network link bridge: %w", rollbackErr))
				}
				return err
			}
			return nil
		}); err != nil {
			return &HostNetworkLinkError{Operation: description, Link: link.Bridge, Cause: err}
		}
	}
	if err := run("configure host network link bridge", "link", "set", "dev", link.Bridge, "mtu", strconv.Itoa(link.MTU), "up"); err != nil {
		return err
	}
	if observed.ExportMaster != link.Bridge {
		if err := run("attach network export to host bridge", "link", "set", "dev", link.ExportInterface, "master", link.Bridge); err != nil {
			return err
		}
	}
	if observed.ExternalMaster != link.Bridge {
		if err := run("attach external interface to host bridge", "link", "set", "dev", link.ExternalInterface, "master", link.Bridge); err != nil {
			return err
		}
	}
	return nil
}

func (c *Live) RemoveHostNetworkLink(ctx context.Context, link HostNetworkLink) error {
	observed, err := c.ObserveHostNetworkLink(ctx, link)
	if err != nil {
		return err
	}
	if !observed.BridgePresent {
		return nil
	}
	if !observed.BridgeOwned || len(observed.UnexpectedMembers) != 0 {
		detail := "bridge ownership does not match"
		if len(observed.UnexpectedMembers) != 0 {
			detail = "bridge has unexpected members: " + strings.Join(observed.UnexpectedMembers, ", ")
		}
		return &HostNetworkLinkConflictError{Link: link.Bridge, Detail: detail}
	}
	runner := c.commandRunner()
	run := func(description string, arguments ...string) error {
		if err := action.Do(ctx, description, func() error {
			return runner.Run(ctx, subprocess.Spec{Operation: "remove host network link", Executable: "ip", Arguments: arguments})
		}); err != nil {
			return &HostNetworkLinkError{Operation: description, Link: link.Bridge, Cause: err}
		}
		return nil
	}
	if observed.ExternalPresent && observed.ExternalMaster == link.Bridge {
		if err := run("detach external interface from host bridge", "link", "set", "dev", link.ExternalInterface, "nomaster"); err != nil {
			return err
		}
	}
	if observed.ExportPresent && observed.ExportMaster == link.Bridge {
		if err := run("detach network export from host bridge", "link", "set", "dev", link.ExportInterface, "nomaster"); err != nil {
			return err
		}
	}
	return run("delete host network link bridge", "link", "delete", link.Bridge)
}

func (c *Live) hostNetworkSnapshot(ctx context.Context) ([]hostLinkSnapshot, []hostRouteSnapshot, error) {
	output := func(operation string, arguments ...string) ([]byte, error) {
		return action.DoValue(ctx, operation, func() ([]byte, error) {
			return c.commandRunner().Output(ctx, subprocess.Spec{Operation: operation, Executable: "ip", Arguments: arguments})
		})
	}
	linkData, err := output("inspect host network interfaces", "-json", "-details", "address", "show")
	if err != nil {
		return nil, nil, err
	}
	var links []hostLinkSnapshot
	if len(strings.TrimSpace(string(linkData))) != 0 {
		if err := json.Unmarshal(linkData, &links); err != nil {
			return nil, nil, fmt.Errorf("decode host network interfaces: %w", err)
		}
	}
	var routes []hostRouteSnapshot
	for _, arguments := range [][]string{{"-json", "route", "show", "table", "all"}, {"-json", "-6", "route", "show", "table", "all"}} {
		data, routeErr := output("inspect host network routes", arguments...)
		if routeErr != nil {
			return nil, nil, routeErr
		}
		if len(strings.TrimSpace(string(data))) == 0 {
			continue
		}
		var family []hostRouteSnapshot
		if err := json.Unmarshal(data, &family); err != nil {
			return nil, nil, fmt.Errorf("decode host network routes: %w", err)
		}
		routes = append(routes, family...)
	}
	return links, routes, nil
}

func hasLinkFlag(flags []string, want string) bool {
	for _, flag := range flags {
		if flag == want {
			return true
		}
	}
	return false
}

func hostLinkHasL3(link hostLinkSnapshot, routes []hostRouteSnapshot) bool {
	for _, address := range link.Addresses {
		if address.Family == "inet6" && address.Scope == "link" {
			continue
		}
		return true
	}
	for _, route := range routes {
		if route.Device != link.IfName {
			continue
		}
		destination := strings.ToLower(route.Destination)
		if strings.HasPrefix(destination, "fe80:") || strings.HasPrefix(destination, "ff00:") {
			continue
		}
		return true
	}
	return false
}

func (c *Live) commandRunner() commandRunner {
	if c.runner == nil {
		return liveRunner{}
	}
	return c.runner
}

func isPermissionError(err error) bool {
	detail := err.Error()
	var captured interface{ DebugOutput() string }
	if errors.As(err, &captured) {
		detail += "\n" + captured.DebugOutput()
	}
	lower := strings.ToLower(detail)
	return errors.Is(err, syscall.EPERM) || strings.Contains(lower, "operation not permitted") || strings.Contains(lower, "permission denied")
}
