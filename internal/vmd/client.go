// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package vmd

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"os"
	"path/filepath"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
	"golang.org/x/sys/unix"
)

type Client struct {
	SocketPath     string
	StateDirectory string
	Config         vmdconfig.VMDConfig
	Getwd          func() (string, error)
	Environ        func() []string
}

func NewClient() *Client {
	return &Client{Config: vmdconfig.Default(), Getwd: os.Getwd, Environ: os.Environ}
}

func (c *Client) Execute(ctx context.Context, arguments []string, stdin, stdout, stderr *os.File) (exitCode int, returnErr error) {
	snapshot, err := newConfigurationSnapshot(c.Config)
	if err != nil {
		return 1, err
	}
	requestCtx, cancelRequest := context.WithTimeout(ctx, snapshot.Value.RequestTimeout)
	defer cancelRequest()
	ctx = requestCtx
	socketPath := c.SocketPath
	if socketPath == "" {
		var err error
		socketPath, err = RuntimeSocketPath()
		if err != nil {
			return 1, err
		}
	}
	directory, err := c.currentDirectory()
	if err != nil {
		return 1, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "command working directory cannot be determined", Cause: err}
	}
	payload, err := json.Marshal(request{Version: protocolVersion, Arguments: arguments, Directory: directory, Environment: c.environment(), StateDir: c.StateDirectory, Configuration: snapshot})
	if err != nil {
		return 1, &diagnostic.Error{Code: diagnostic.CodeInternal, Summary: "vm daemon request cannot be encoded", Cause: err}
	}
	if len(payload) > maximumPacketBytes {
		return 1, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "vm daemon request is too large", Fields: []diagnostic.Field{{Label: "maximum size", Value: "1 MiB"}}}
	}
	address := &net.UnixAddr{Name: socketPath, Net: "unixpacket"}
	connection, err := net.DialUnix("unixpacket", nil, address)
	if err != nil {
		code := diagnostic.CodeUnavailable
		if errors.Is(err, os.ErrPermission) {
			code = diagnostic.CodePermission
		}
		return 1, &diagnostic.Error{
			Code: code, Summary: "vm daemon is unavailable",
			Fields: []diagnostic.Field{{Label: "expected socket", Value: socketPath}},
			Hint:   "run 'vm setup' as the current user, then retry", Cause: err,
		}
	}
	defer func() {
		if closeErr := connection.Close(); closeErr != nil && !errors.Is(closeErr, net.ErrClosed) {
			cleanup := &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon connection could not be closed", Fields: []diagnostic.Field{{Label: "socket", Value: socketPath}}, Cause: closeErr}
			if returnErr == nil {
				exitCode, returnErr = 1, cleanup
			} else {
				returnErr = diagnostic.WithRelated(returnErr, cleanup)
			}
		}
	}()
	stopCancellation := context.AfterFunc(ctx, func() {
		if deadlineErr := connection.SetDeadline(time.Now()); deadlineErr != nil && !errors.Is(deadlineErr, net.ErrClosed) {
			log.Printf("vm daemon client: interrupt request wait: %v", deadlineErr)
		}
	})
	defer stopCancellation()

	rights := unix.UnixRights(int(stdin.Fd()), int(stdout.Fd()), int(stderr.Fd()))
	written, controlWritten, err := connection.WriteMsgUnix(payload, rights, nil)
	if err != nil || written != len(payload) || controlWritten != len(rights) {
		if err == nil {
			err = io.ErrShortWrite
		}
		if ctxErr := context.Cause(ctx); ctxErr != nil {
			return 1, ctxErr
		}
		return 1, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon request could not be sent", Fields: []diagnostic.Field{{Label: "socket", Value: socketPath}}, Hint: "check the user service with 'systemctl --user status vm-daemon.service'", Cause: err}
	}

	responsePacket := make([]byte, 64<<10)
	count, _, flags, _, err := connection.ReadMsgUnix(responsePacket, nil)
	if err != nil {
		if ctxErr := context.Cause(ctx); ctxErr != nil {
			return 1, ctxErr
		}
		return 1, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon response could not be received", Fields: []diagnostic.Field{{Label: "socket", Value: socketPath}}, Hint: "check the user service with 'systemctl --user status vm-daemon.service'", Cause: err}
	}
	if flags&unix.MSG_TRUNC != 0 {
		return 1, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon response violated the protocol", Fields: []diagnostic.Field{{Label: "reason", Value: "response packet was truncated"}}}
	}
	var result response
	if err := json.Unmarshal(responsePacket[:count], &result); err != nil {
		return 1, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon response violated the protocol", Fields: []diagnostic.Field{{Label: "reason", Value: "response was not valid JSON"}}, Cause: err}
	}
	if result.Version != protocolVersion {
		return 1, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "vm daemon protocol version does not match", Fields: []diagnostic.Field{{Label: "socket", Value: socketPath}}, Hint: "restart vm-daemon.service so it uses the same vm executable"}
	}
	if result.ExitCode < 0 || result.ExitCode > 255 {
		return 1, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "vm daemon response violated the protocol", Fields: []diagnostic.Field{{Label: "reason", Value: "exit status was outside 0 through 255"}}}
	}
	if result.Error != nil {
		return result.ExitCode, result.Error.diagnostic()
	}
	return result.ExitCode, nil
}

func (c *Client) currentDirectory() (string, error) {
	getwd := c.Getwd
	if getwd == nil {
		getwd = os.Getwd
	}
	directory, err := getwd()
	if err != nil {
		return "", err
	}
	return filepath.Abs(directory)
}

func (c *Client) environment() []string {
	environ := c.Environ
	if environ == nil {
		environ = os.Environ
	}
	return environ()
}
