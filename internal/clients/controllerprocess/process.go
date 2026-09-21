// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package controllerprocess invokes a packaged logical-device executable.
package controllerprocess

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"golang.org/x/sys/unix"
)

// Run passes authority only over an inherited socket. No daemon pathname,
// machine lookup API, credentials, or host environment is supplied to the model.
// This is a long-lived worker, not a captured batch subprocess.
func Run(ctx context.Context, executable string, serve func(context.Context, net.Conn) error) (returnErr error) {
	fds, err := unix.Socketpair(unix.AF_UNIX, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return processError(err)
	}
	parent, child := os.NewFile(uintptr(fds[0]), "controller-parent"), os.NewFile(uintptr(fds[1]), "controller-child")
	conn, err := net.FileConn(parent)
	closeErr := parent.Close()
	if err != nil {
		return processError(errors.Join(err, closeErr, child.Close()))
	}
	defer func() {
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			returnErr = errors.Join(returnErr, err)
		}
	}()
	if closeErr != nil {
		return processError(errors.Join(closeErr, child.Close()))
	}
	workerCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	var stderr limitedBuffer
	cmd := exec.CommandContext(workerCtx, executable, "--vmctl-controller")
	cmd.Env = []string{"LANG=C.UTF-8"}
	cmd.ExtraFiles = []*os.File{child}
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return processError(errors.Join(err, child.Close()))
	}
	if err := child.Close(); err != nil {
		cancel()
		return processError(errors.Join(err, cmd.Wait()))
	}
	served := make(chan error, 1)
	go func() { served <- serve(workerCtx, conn) }()
	waited := make(chan error, 1)
	go func() { waited <- cmd.Wait() }()
	var serviceErr, processErr error
	select {
	case serviceErr = <-served:
		// Main closes its capability socket before rendering a terminal error.
		// Let that ordinary exit finish before escalating to cancellation.
		if errors.Is(serviceErr, io.EOF) && ctx.Err() == nil {
			timer := time.NewTimer(250 * time.Millisecond)
			select {
			case processErr = <-waited:
			case <-timer.C:
				cancel()
				processErr = <-waited
			case <-ctx.Done():
				cancel()
				processErr = <-waited
			}
			timer.Stop()
		} else {
			cancel()
			processErr = <-waited
		}
	case processErr = <-waited:
		cancel()
		if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			returnErr = err
		}
		serviceErr = <-served
	}
	if ctx.Err() != nil {
		return errors.Join(ctx.Err(), returnErr)
	}
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device controller stopped", Fields: []diagnostic.Field{{Label: "controller output", Value: strings.TrimSpace(stderr.String())}}, Cause: errors.Join(serviceErr, processErr, returnErr)}
}

type limitedBuffer struct{ bytes.Buffer }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	n := len(p)
	if remaining := (64 << 10) - b.Len(); remaining > 0 {
		if len(p) > remaining {
			p = p[:remaining]
		}
		if _, err := b.Buffer.Write(p); err != nil {
			return 0, err
		}
	}
	return n, nil
}
func processError(cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device controller process cannot be started", Cause: cause}
}
