// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build linux

package vsock

import (
	"errors"
	"io"
	"strconv"
	"sync"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"golang.org/x/sys/unix"
)

type Listener struct {
	mu sync.Mutex
	fd int
}

type Connection struct {
	mu      sync.Mutex
	fd      int
	peerCID uint32
}

type Conn interface {
	io.ReadWriteCloser
	PeerCID() uint32
	SetDeadline(time.Time) error
}

func Listen(port uint32) (*Listener, error) {
	fd, err := unix.Socket(unix.AF_VSOCK, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		return nil, listenerError("BMC power listener socket cannot be opened", port, err)
	}
	listener := &Listener{fd: fd}
	if err := unix.Bind(fd, &unix.SockaddrVM{CID: unix.VMADDR_CID_ANY, Port: port}); err != nil {
		return nil, errors.Join(listenerError("BMC power listener port cannot be bound", port, err), listener.Close())
	}
	if err := unix.Listen(fd, 128); err != nil {
		return nil, errors.Join(listenerError("BMC power listener cannot accept connections", port, err), listener.Close())
	}
	return listener, nil
}

func (l *Listener) Accept() (Conn, error) {
	l.mu.Lock()
	fd := l.fd
	l.mu.Unlock()
	if fd < 0 {
		return nil, io.ErrClosedPipe
	}
	accepted, address, err := unix.Accept4(fd, unix.SOCK_CLOEXEC)
	if err != nil {
		if errors.Is(err, unix.EBADF) || errors.Is(err, unix.EINVAL) {
			return nil, io.ErrClosedPipe
		}
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power listener cannot accept a guest connection", Cause: err}
	}
	peer, ok := address.(*unix.SockaddrVM)
	if !ok {
		closeErr := unix.Close(accepted)
		return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power peer identity violated the transport contract", Cause: errors.Join(errors.New("accepted address was not AF_VSOCK"), closeErr)}
	}
	return &Connection{fd: accepted, peerCID: peer.CID}, nil
}

func (l *Listener) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.fd < 0 {
		return nil
	}
	fd := l.fd
	l.fd = -1
	if err := unix.Close(fd); err != nil && !errors.Is(err, unix.EBADF) {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power listener cannot be closed", Cause: err}
	}
	return nil
}

func (c *Connection) PeerCID() uint32 { return c.peerCID }

func (c *Connection) Read(payload []byte) (int, error) {
	fd, err := c.descriptor()
	if err != nil {
		return 0, err
	}
	for {
		count, readErr := unix.Read(fd, payload)
		if errors.Is(readErr, unix.EINTR) {
			continue
		}
		if count == 0 && readErr == nil {
			return 0, io.EOF
		}
		if readErr != nil {
			return count, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power request cannot be read", Cause: readErr}
		}
		return count, nil
	}
}

func (c *Connection) Write(payload []byte) (int, error) {
	fd, err := c.descriptor()
	if err != nil {
		return 0, err
	}
	for {
		count, writeErr := unix.Write(fd, payload)
		if errors.Is(writeErr, unix.EINTR) {
			continue
		}
		if writeErr != nil {
			return count, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power response cannot be written", Cause: writeErr}
		}
		return count, nil
	}
}

func (c *Connection) SetDeadline(deadline time.Time) error {
	fd, err := c.descriptor()
	if err != nil {
		return err
	}
	duration := time.Until(deadline)
	if duration < 0 {
		duration = 0
	}
	timeval := unix.NsecToTimeval(duration.Nanoseconds())
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_RCVTIMEO, &timeval); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power connection receive deadline cannot be set", Cause: err}
	}
	if err := unix.SetsockoptTimeval(fd, unix.SOL_SOCKET, unix.SO_SNDTIMEO, &timeval); err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power connection send deadline cannot be set", Cause: err}
	}
	return nil
}

func (c *Connection) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fd < 0 {
		return nil
	}
	fd := c.fd
	c.fd = -1
	if err := unix.Close(fd); err != nil && !errors.Is(err, unix.EBADF) {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "BMC power connection cannot be closed", Cause: err}
	}
	return nil
}

func (c *Connection) descriptor() (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.fd < 0 {
		return -1, io.ErrClosedPipe
	}
	return c.fd, nil
}

func listenerError(summary string, port uint32, cause error) error {
	code := diagnostic.CodeUnavailable
	if errors.Is(cause, unix.EACCES) || errors.Is(cause, unix.EPERM) {
		code = diagnostic.CodePermission
	}
	return &diagnostic.Error{Code: code, Summary: summary, Fields: []diagnostic.Field{{Label: "host vsock port", Value: strconv.FormatUint(uint64(port), 10)}}, Hint: "stop any legacy NICo power controller using this port, then restart vm-daemon.service", Cause: cause}
}
