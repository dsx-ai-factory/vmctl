// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

func TestDaemonExecutesCommandWithCallerContextAndStreams(t *testing.T) {
	root := t.TempDir()
	runtimeDirectory := filepath.Join(root, "runtime")
	if err := os.Mkdir(runtimeDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(runtimeDirectory, "vm", SocketName)
	worker := filepath.Join(root, "worker")
	workerScript := "#!/bin/sh\n" +
		"read line\n" +
		"printf 'cwd=%s\\nmarker=%s\\ninput=%s\\nargument=%s\\n' \"$PWD\" \"$VM_DAEMON_CHILD\" \"$line\" \"$1\"\n" +
		"printf 'worker stderr\\n' >&2\n" +
		"exit 7\n"
	if err := os.WriteFile(worker, []byte(workerScript), 0o700); err != nil {
		t.Fatal(err)
	}

	serverContext, cancelServer := context.WithCancel(t.Context())
	server := &Server{SocketPath: socketPath, Executable: func() (string, error) { return worker, nil }, EffectiveUID: os.Geteuid}
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Serve(serverContext) }()
	waitForSocket(t, socketPath)
	socketInfo, err := os.Lstat(socketPath)
	if err != nil {
		t.Fatal(err)
	}
	if socketInfo.Mode().Perm() != 0o600 {
		t.Fatalf("socket permissions = %o, want 600", socketInfo.Mode().Perm())
	}
	runtimeInfo, err := os.Stat(filepath.Dir(socketPath))
	if err != nil {
		t.Fatal(err)
	}
	if runtimeInfo.Mode().Perm() != 0o700 {
		t.Fatalf("runtime permissions = %o, want 700", runtimeInfo.Mode().Perm())
	}
	duplicate := &Server{SocketPath: socketPath, EffectiveUID: os.Geteuid}
	if err := duplicate.Serve(t.Context()); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Fatalf("duplicate daemon error = %v", err)
	}

	stdin := openTestStream(t, filepath.Join(root, "stdin"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	if _, err := stdin.WriteString("request body\n"); err != nil {
		t.Fatal(err)
	}
	if _, err := stdin.Seek(0, 0); err != nil {
		t.Fatal(err)
	}
	stdout := openTestStream(t, filepath.Join(root, "stdout"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	stderr := openTestStream(t, filepath.Join(root, "stderr"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	workingDirectory := filepath.Join(root, "project")
	if err := os.Mkdir(workingDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	client := &Client{
		SocketPath:     socketPath,
		StateDirectory: filepath.Join(root, "state"),
		Getwd:          func() (string, error) { return workingDirectory, nil },
		Environ:        func() []string { return []string{"PATH=" + os.Getenv("PATH"), ChildEnvironment + "=untrusted"} },
	}
	code, err := client.Execute(t.Context(), []string{"ps"}, stdin, stdout, stderr)
	if err != nil {
		t.Fatal(err)
	}
	if code != 7 {
		t.Fatalf("exit code = %d, want 7", code)
	}
	if err := stdout.Sync(); err != nil {
		t.Fatal(err)
	}
	output, err := os.ReadFile(stdout.Name())
	if err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{"cwd=" + workingDirectory, "marker=1", "input=request body", "argument=ps"} {
		if !strings.Contains(string(output), expected) {
			t.Fatalf("stdout %q missing %q", output, expected)
		}
	}
	errorOutput, err := os.ReadFile(stderr.Name())
	if err != nil {
		t.Fatal(err)
	}
	if string(errorOutput) != "worker stderr\n" {
		t.Fatalf("stderr = %q", errorOutput)
	}

	cancelServer()
	select {
	case err := <-serverDone:
		if err != nil {
			t.Fatalf("server shutdown: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
}

func TestDaemonManagesStateRegistryWithoutStartingWorker(t *testing.T) {
	root := t.TempDir()
	runtimeDirectory := filepath.Join(root, "runtime")
	if err := os.Mkdir(runtimeDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(runtimeDirectory, "vm", SocketName)
	registry := &FileStateRegistry{Path: filepath.Join(root, "config", "vm", "daemon-state-dirs.json")}
	alpha := filepath.Join(root, "alpha")
	beta := filepath.Join(root, "beta")
	for _, directory := range []string{beta, alpha} {
		if err := registry.Register(t.Context(), directory, vmdconfig.Default()); err != nil {
			t.Fatal(err)
		}
	}
	serverContext, cancelServer := context.WithCancel(t.Context())
	server := &Server{
		SocketPath: socketPath, EffectiveUID: os.Geteuid, Registry: registry,
		StateRemoval: func(_ context.Context, directory string, _ vmdconfig.VMDConfig, registryPath string) error {
			if directory != beta || registryPath != registry.Path {
				t.Fatalf("state removal input = %q, %q", directory, registryPath)
			}
			return nil
		},
		Executable: func() (string, error) {
			return "", errors.New("state management must not start a command worker")
		},
	}
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.ServeCommands(serverContext) }()
	waitForSocket(t, socketPath)

	client := NewClient()
	client.SocketPath = socketPath
	states, err := client.States(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 2 || states[0].Directory != alpha || states[1].Directory != beta {
		t.Fatalf("daemon states = %#v", states)
	}
	selected, err := client.SetDefaultState(t.Context(), states[1].ID[:12])
	if err != nil {
		t.Fatal(err)
	}
	if selected.Directory != beta || !selected.Default {
		t.Fatalf("daemon selected state = %#v", selected)
	}
	defaultDirectory, ok, err := registry.DefaultDirectory()
	if err != nil {
		t.Fatal(err)
	}
	if !ok || defaultDirectory != beta {
		t.Fatalf("persisted default = %q, %t; want %q, true", defaultDirectory, ok, beta)
	}
	removed, err := client.RemoveState(t.Context(), states[1].ID[:12])
	if err != nil {
		t.Fatal(err)
	}
	if removed.Directory != beta {
		t.Fatalf("daemon removed state = %#v", removed)
	}
	states, err = client.States(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 || states[0].Directory != alpha {
		t.Fatalf("daemon states after removal = %#v", states)
	}
	if directory, ok, err := registry.DefaultDirectory(); err != nil || ok || directory != "" {
		t.Fatalf("persisted default after removal = %q, %t, %v", directory, ok, err)
	}

	cancelServer()
	select {
	case err := <-serverDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
}

func TestDaemonWaitsForInFlightCommandBeforeRemovingState(t *testing.T) {
	root := t.TempDir()
	runtimeDirectory := filepath.Join(root, "runtime")
	if err := os.Mkdir(runtimeDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	startedPath := filepath.Join(root, "started")
	releasePath := filepath.Join(root, "release")
	worker := filepath.Join(root, "worker")
	workerScript := "#!/bin/sh\n" +
		"printf 'started\\n' > \"$VM_DAEMON_STARTED\"\n" +
		"while [ ! -e \"$VM_DAEMON_RELEASE\" ]; do sleep 0.01; done\n"
	if err := os.WriteFile(worker, []byte(workerScript), 0o700); err != nil {
		t.Fatal(err)
	}

	socketPath := filepath.Join(runtimeDirectory, "vm", SocketName)
	registry := &FileStateRegistry{Path: filepath.Join(root, "config", "vm", "daemon-state-dirs.json")}
	removalStarted := make(chan struct{})
	serverContext, cancelServer := context.WithCancel(t.Context())
	server := &Server{
		SocketPath: socketPath, EffectiveUID: os.Geteuid, Registry: registry,
		Executable: func() (string, error) { return worker, nil },
		StateRemoval: func(context.Context, string, vmdconfig.VMDConfig, string) error {
			close(removalStarted)
			return nil
		},
	}
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.ServeCommands(serverContext) }()
	defer func() {
		cancelServer()
		select {
		case err := <-serverDone:
			if err != nil {
				t.Errorf("server shutdown: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	}()
	waitForSocket(t, socketPath)

	input := openTestStream(t, filepath.Join(root, "input"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	output := openTestStream(t, filepath.Join(root, "output"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	errorOutput := openTestStream(t, filepath.Join(root, "error"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	stateDirectory := filepath.Join(root, "state")
	client := &Client{
		SocketPath: socketPath, StateDirectory: stateDirectory,
		Getwd: func() (string, error) { return root, nil },
		Environ: func() []string {
			return []string{"PATH=" + os.Getenv("PATH"), "VM_DAEMON_STARTED=" + startedPath, "VM_DAEMON_RELEASE=" + releasePath}
		},
	}
	commandDone := make(chan error, 1)
	go func() {
		code, err := client.Execute(t.Context(), []string{"ps"}, input, output, errorOutput)
		if err == nil && code != 0 {
			err = fmt.Errorf("command exit code = %d", code)
		}
		commandDone <- err
	}()
	waitForFile(t, startedPath)
	states, err := client.States(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(states) != 1 || states[0].Directory != stateDirectory {
		t.Fatalf("registered states = %#v", states)
	}
	removeDone := make(chan error, 1)
	go func() {
		_, err := client.RemoveState(t.Context(), states[0].ID[:12])
		removeDone <- err
	}()
	select {
	case <-removalStarted:
		t.Fatal("state removal started while a command worker was in flight")
	case <-time.After(100 * time.Millisecond):
	}
	if err := os.WriteFile(releasePath, []byte("release\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-commandDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("command did not finish")
	}
	select {
	case err := <-removeDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("state removal did not finish after the command")
	}
}

func TestDaemonCompletesStartupReconciliationBeforeServing(t *testing.T) {
	root := t.TempDir()
	runtimeDirectory := filepath.Join(root, "runtime")
	if err := os.Mkdir(runtimeDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(runtimeDirectory, "vm", SocketName)
	started := make(chan struct{})
	release := make(chan struct{})
	ready := make(chan error, 1)
	serverContext, cancelServer := context.WithCancel(t.Context())
	server := &Server{
		SocketPath: socketPath, EffectiveUID: os.Geteuid,
		Startup: func(ctx context.Context) ([]error, error) {
			close(started)
			select {
			case <-release:
				return nil, nil
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		},
		Ready: func() error {
			info, err := os.Lstat(socketPath)
			if err == nil && info.Mode().Perm() != 0o600 {
				err = fmt.Errorf("socket permissions = %o, want 600", info.Mode().Perm())
			}
			ready <- err
			return err
		},
	}
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.ServeCommands(serverContext) }()
	<-started
	if connection, err := net.DialTimeout("unixpacket", socketPath, 50*time.Millisecond); err == nil {
		if closeErr := connection.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		t.Fatal("daemon accepted a connection before startup reconciliation completed")
	}
	select {
	case err := <-ready:
		t.Fatalf("daemon reported readiness before startup reconciliation completed: %v", err)
	default:
	}
	close(release)
	select {
	case err := <-ready:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("daemon did not report readiness")
	}
	cancelServer()
	select {
	case err := <-serverDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server did not stop")
	}
}

func TestDaemonFailsWhenReadinessCannotBeReported(t *testing.T) {
	root := t.TempDir()
	runtimeDirectory := filepath.Join(root, "runtime")
	if err := os.Mkdir(runtimeDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	socketPath := filepath.Join(runtimeDirectory, "vm", SocketName)
	cause := errors.New("notification socket rejected readiness")
	server := &Server{
		SocketPath: socketPath, EffectiveUID: os.Geteuid,
		Ready: func() error { return cause },
	}
	err := server.ServeCommands(t.Context())
	want := "vm daemon readiness could not be reported\n" +
		"  expected socket: " + socketPath + "\n" +
		"  hint: inspect vm-daemon.service with 'systemctl --user status vm-daemon.service', then restart it"
	if err == nil || err.Error() != want || !errors.Is(err, cause) {
		t.Fatalf("ServeCommands() error = %q, want %q wrapping notification failure", err, want)
	}
	if _, statErr := os.Lstat(socketPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("socket after readiness failure = %v, want absent", statErr)
	}
}

func TestDaemonFailsWhenStartupInventoryCannotBeRead(t *testing.T) {
	root := t.TempDir()
	runtimeDirectory := filepath.Join(root, "runtime")
	if err := os.Mkdir(runtimeDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	cause := errors.New("registry is corrupt")
	socketPath := filepath.Join(runtimeDirectory, "vm", SocketName)
	server := &Server{
		SocketPath: socketPath, EffectiveUID: os.Geteuid,
		Startup: func(context.Context) ([]error, error) { return nil, cause },
	}
	err := server.ServeCommands(t.Context())
	if !errors.Is(err, cause) || !strings.Contains(err.Error(), "startup reconciliation could not be completed") {
		t.Fatalf("ServeCommands() error = %v, want startup inventory failure", err)
	}
	if _, statErr := os.Lstat(socketPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("socket after startup failure = %v, want absent", statErr)
	}
}

func TestDaemonDispatchesAcceptedCommandsConcurrently(t *testing.T) {
	root := t.TempDir()
	runtimeDirectory := filepath.Join(root, "runtime")
	if err := os.Mkdir(runtimeDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	markers := filepath.Join(root, "markers")
	if err := os.Mkdir(markers, 0o700); err != nil {
		t.Fatal(err)
	}
	worker := filepath.Join(root, "worker")
	workerScript := "#!/bin/sh\n" +
		"marker_dir=$VM_DAEMON_CONCURRENCY_MARKERS\n" +
		": > \"$marker_dir/$2\"\n" +
		"attempt=0\n" +
		"while [ ! -e \"$marker_dir/one\" ] || [ ! -e \"$marker_dir/two\" ]; do\n" +
		"  attempt=$((attempt + 1))\n" +
		"  if [ \"$attempt\" -ge 100 ]; then exit 9; fi\n" +
		"  sleep 0.02\n" +
		"done\n"
	if err := os.WriteFile(worker, []byte(workerScript), 0o700); err != nil {
		t.Fatal(err)
	}

	socketPath := filepath.Join(runtimeDirectory, "vm", SocketName)
	serverContext, cancelServer := context.WithCancel(t.Context())
	server := &Server{SocketPath: socketPath, Executable: func() (string, error) { return worker, nil }, EffectiveUID: os.Geteuid}
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Serve(serverContext) }()
	defer func() {
		cancelServer()
		select {
		case err := <-serverDone:
			if err != nil {
				t.Errorf("server shutdown: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	}()
	waitForSocket(t, socketPath)

	input := openTestStream(t, filepath.Join(root, "input"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	output := openTestStream(t, filepath.Join(root, "output"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	errorOutput := openTestStream(t, filepath.Join(root, "error"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	type commandResult struct {
		name string
		code int
		err  error
	}
	results := make(chan commandResult, 2)
	ctx, cancelRequests := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelRequests()
	for _, name := range []string{"one", "two"} {
		go func(name string) {
			client := &Client{
				SocketPath:     socketPath,
				StateDirectory: filepath.Join(root, "state"),
				Getwd:          func() (string, error) { return root, nil },
				Environ: func() []string {
					return []string{"PATH=" + os.Getenv("PATH"), "VM_DAEMON_CONCURRENCY_MARKERS=" + markers}
				},
			}
			code, err := client.Execute(ctx, []string{"ps", name}, input, output, errorOutput)
			results <- commandResult{name: name, code: code, err: err}
		}(name)
	}
	for range 2 {
		result := <-results
		if result.err != nil || result.code != 0 {
			t.Errorf("%s command = exit %d, %v; want success", result.name, result.code, result.err)
		}
	}
}

func TestDaemonInterruptsShellProcessGroup(t *testing.T) {
	root := t.TempDir()
	runtimeDirectory := filepath.Join(root, "runtime")
	if err := os.Mkdir(runtimeDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	proxyPIDPath := filepath.Join(root, "proxy.pid")
	worker := filepath.Join(root, "vm-worker")
	workerScript := "#!/bin/sh\n" +
		"test \"$1\" = shell || exit 9\n" +
		"(\n" +
		"  trap '' HUP INT TERM\n" +
		"  while :; do sleep 60; done\n" +
		") &\n" +
		"proxy_pid=$!\n" +
		"printf '%s\\n' \"$proxy_pid\" > \"$VM_DAEMON_PROXY_PID\"\n" +
		"wait \"$proxy_pid\"\n"
	if err := os.WriteFile(worker, []byte(workerScript), 0o700); err != nil {
		t.Fatal(err)
	}

	socketPath := filepath.Join(runtimeDirectory, "vm", SocketName)
	serverContext, cancelServer := context.WithCancel(t.Context())
	server := &Server{SocketPath: socketPath, Executable: func() (string, error) { return worker, nil }, EffectiveUID: os.Geteuid}
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.Serve(serverContext) }()
	defer func() {
		cancelServer()
		select {
		case err := <-serverDone:
			if err != nil {
				t.Errorf("server shutdown: %v", err)
			}
		case <-time.After(5 * time.Second):
			t.Error("server did not stop")
		}
	}()
	waitForSocket(t, socketPath)

	input := openTestStream(t, filepath.Join(root, "input"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	output := openTestStream(t, filepath.Join(root, "output"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	errorOutput := openTestStream(t, filepath.Join(root, "error"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	client := &Client{
		SocketPath: socketPath, StateDirectory: filepath.Join(root, "state"),
		Getwd: func() (string, error) { return root, nil },
		Environ: func() []string {
			return []string{"PATH=" + os.Getenv("PATH"), "VM_DAEMON_PROXY_PID=" + proxyPIDPath}
		},
	}
	requestContext, cancelRequest := context.WithCancel(t.Context())
	clientDone := make(chan error, 1)
	go func() {
		_, err := client.Execute(requestContext, []string{"shell", "node"}, input, output, errorOutput)
		clientDone <- err
	}()
	proxyPID := waitForPIDFile(t, proxyPIDPath)
	if !processRunning(proxyPID) {
		t.Fatalf("proxy process %d exited before interruption", proxyPID)
	}
	cancelRequest()
	select {
	case err := <-clientDone:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("shell interruption error = %v, want context cancellation", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("vm shell request hung after interruption")
	}
	waitForProcessExit(t, proxyPID)
}

func TestDaemonShutdownInterruptsPostTimeoutLifecycleWorker(t *testing.T) {
	root := t.TempDir()
	runtimeDirectory := filepath.Join(root, "runtime")
	if err := os.Mkdir(runtimeDirectory, 0o700); err != nil {
		t.Fatal(err)
	}
	workerPIDPath := filepath.Join(root, "lifecycle-worker.pid")
	worker := filepath.Join(root, "vm-worker")
	workerScript := "#!/bin/sh\n" +
		"test \"$1\" = restart || exit 9\n" +
		"sleep 0.02\n" +
		"printf '%s\\n' \"$$\" > \"$VM_DAEMON_LIFECYCLE_PID\"\n" +
		"trap '' HUP INT TERM\n" +
		"while :; do sleep 60; done\n"
	if err := os.WriteFile(worker, []byte(workerScript), 0o700); err != nil {
		t.Fatal(err)
	}

	socketPath := filepath.Join(runtimeDirectory, "vm", SocketName)
	serverContext, cancelServer := context.WithCancel(t.Context())
	server := &Server{SocketPath: socketPath, Executable: func() (string, error) { return worker, nil }, EffectiveUID: os.Geteuid, Stderr: io.Discard}
	serverDone := make(chan error, 1)
	go func() { serverDone <- server.ServeCommands(serverContext) }()
	waitForSocket(t, socketPath)

	input := openTestStream(t, filepath.Join(root, "input"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	output := openTestStream(t, filepath.Join(root, "output"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	errorOutput := openTestStream(t, filepath.Join(root, "error"), os.O_CREATE|os.O_RDWR|os.O_TRUNC)
	client := &Client{
		SocketPath: socketPath, StateDirectory: filepath.Join(root, "state"),
		Getwd: func() (string, error) { return root, nil },
		Environ: func() []string {
			return []string{"PATH=" + os.Getenv("PATH"), "VM_DAEMON_LIFECYCLE_PID=" + workerPIDPath}
		},
	}
	type lifecycleResult struct {
		code int
		err  error
	}
	clientDone := make(chan lifecycleResult, 1)
	go func() {
		code, err := client.Execute(t.Context(), []string{"restart", "node"}, input, output, errorOutput)
		clientDone <- lifecycleResult{code: code, err: err}
	}()
	workerPID := waitForPIDFile(t, workerPIDPath)
	if !processRunning(workerPID) {
		t.Fatalf("lifecycle worker %d exited before daemon shutdown", workerPID)
	}

	cancelServer()
	select {
	case err := <-serverDone:
		if err != nil {
			t.Fatalf("server shutdown: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("daemon did not stop promptly with a post-timeout lifecycle worker in flight")
	}
	select {
	case result := <-clientDone:
		if result.err != nil {
			t.Logf("lifecycle client ended with daemon-shutdown transport error: %v", result.err)
		} else if result.code == 0 {
			t.Fatal("lifecycle client reported success after its worker was interrupted")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("lifecycle client did not return after daemon shutdown")
	}
	waitForProcessExit(t, workerPID)
}

func TestClientReportsMissingDaemonWithSetupHint(t *testing.T) {
	root := t.TempDir()
	client := &Client{SocketPath: filepath.Join(root, "missing.sock")}
	input := openTestStream(t, filepath.Join(root, "input"), os.O_CREATE|os.O_RDWR)
	output := openTestStream(t, filepath.Join(root, "output"), os.O_CREATE|os.O_RDWR)
	errorOutput := openTestStream(t, filepath.Join(root, "error"), os.O_CREATE|os.O_RDWR)
	_, err := client.Execute(t.Context(), []string{"ps"}, input, output, errorOutput)
	if err == nil || !strings.Contains(err.Error(), "run 'vm setup'") {
		t.Fatalf("error = %v", err)
	}
}

func TestDaemonRejectsPermissiveRuntimeParent(t *testing.T) {
	root := t.TempDir()
	runtimeDirectory := filepath.Join(root, "runtime")
	if err := os.Mkdir(runtimeDirectory, 0o755); err != nil {
		t.Fatal(err)
	}
	server := &Server{SocketPath: filepath.Join(runtimeDirectory, "vm", SocketName), EffectiveUID: os.Geteuid}
	err := server.Serve(t.Context())
	if err == nil || !strings.Contains(err.Error(), "runtime parent is unsafe") {
		t.Fatalf("error = %v", err)
	}
}

func waitForSocket(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if info, err := os.Lstat(path); err == nil && info.Mode()&os.ModeSocket != 0 {
			return
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("socket %s was not created", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitForFile(t *testing.T, path string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, err := os.Stat(path); err == nil {
			return
		} else if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("file %s was not created", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func openTestStream(t *testing.T, path string, flags int) *os.File {
	t.Helper()
	file, err := os.OpenFile(path, flags, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := file.Close(); err != nil && !errors.Is(err, os.ErrClosed) {
			t.Errorf("close %s: %v", path, err)
		}
	})
	return file
}

func waitForPIDFile(t *testing.T, path string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		payload, err := os.ReadFile(path)
		if err == nil {
			pid, parseErr := strconv.Atoi(strings.TrimSpace(string(payload)))
			if parseErr != nil {
				t.Fatalf("parse proxy PID %q: %v", payload, parseErr)
			}
			return pid
		}
		if !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if time.Now().After(deadline) {
			t.Fatalf("PID file %s was not created", path)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func waitForProcessExit(t *testing.T, pid int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for processRunning(pid) {
		if time.Now().After(deadline) {
			t.Fatalf("proxy process %d survived shell interruption", pid)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func processRunning(pid int) bool {
	stat, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "stat"))
	if errors.Is(err, os.ErrNotExist) {
		return false
	}
	if err != nil {
		return true
	}
	fields := strings.Fields(string(stat))
	return len(fields) < 3 || fields[2] != "Z"
}
