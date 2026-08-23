// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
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
	code, err := client.Execute(t.Context(), []string{"list"}, stdin, stdout, stderr)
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
	for _, expected := range []string{"cwd=" + workingDirectory, "marker=1", "input=request body", "argument=list"} {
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
			code, err := client.Execute(ctx, []string{"list", name}, input, output, errorOutput)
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

func TestClientReportsMissingDaemonWithSetupHint(t *testing.T) {
	root := t.TempDir()
	client := &Client{SocketPath: filepath.Join(root, "missing.sock")}
	input := openTestStream(t, filepath.Join(root, "input"), os.O_CREATE|os.O_RDWR)
	output := openTestStream(t, filepath.Join(root, "output"), os.O_CREATE|os.O_RDWR)
	errorOutput := openTestStream(t, filepath.Join(root, "error"), os.O_CREATE|os.O_RDWR)
	_, err := client.Execute(t.Context(), []string{"list"}, input, output, errorOutput)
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
