// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package transport

import (
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"sync"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

const MaxMessage = device.MaxMessageSize
const QueueSize = 256

type Link struct {
	mu        sync.Mutex
	connected bool
	tx        chan []byte
	rx        chan []byte
	cancel    context.CancelFunc
	done      chan struct{}
	listener  net.Listener
}

// Open starts the framework transport. A listening endpoint binds immediately;
// a connecting endpoint can start before its peer. Authentication finishes before
// Connected becomes true or any application message is delivered.
func Open(c Config) (*Link, error) {
	tlsConfig, err := c.TLS()
	if err != nil {
		return nil, err
	}
	l := &Link{tx: make(chan []byte, QueueSize), rx: make(chan []byte, QueueSize), done: make(chan struct{})}
	if c.Server {
		l.listener, err = net.Listen(c.Network, c.Address)
		if err != nil {
			return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device peer listener cannot be opened", Cause: err}
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	go l.run(ctx, c, tlsConfig)
	return l, nil
}

func (l *Link) Connected() bool { l.mu.Lock(); defer l.mu.Unlock(); return l.connected }
func (l *Link) Pending() int    { return len(l.rx) }
func (l *Link) TrySend(data []byte) device.SendResult {
	l.mu.Lock()
	defer l.mu.Unlock()
	if len(data) == 0 || len(data) > MaxMessage {
		return device.SendInvalid
	}
	if !l.connected {
		return device.SendDisconnected
	}
	select {
	case l.tx <- append([]byte(nil), data...):
		return device.SendQueued
	default:
		return device.SendFull
	}
}
func (l *Link) TryReceive() ([]byte, bool) {
	select {
	case data := <-l.rx:
		return data, true
	default:
		return nil, false
	}
}

func (l *Link) Close() error {
	l.cancel()
	var err error
	if l.listener != nil {
		err = closeListener(l.listener)
	}
	<-l.done
	return err
}

func closeListener(listener net.Listener) error {
	if err := listener.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device peer listener cannot be closed", Cause: err}
	}
	return nil
}

func closeConn(conn net.Conn) error {
	if err := conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device peer connection cannot be closed", Cause: err}
	}
	return nil
}

func (l *Link) run(ctx context.Context, c Config, tc *tls.Config) {
	defer close(l.done)
	for ctx.Err() == nil {
		err := l.connect(ctx, c, tc)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			log.Printf("vmctl device transport: warning: %v; retrying", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(time.Second):
		}
	}
}

func (l *Link) connect(ctx context.Context, c Config, tc *tls.Config) (returnErr error) {
	defer func() {
		if returnErr != nil && diagnostic.Primary(returnErr) == nil {
			returnErr = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device peer transport failed", Cause: returnErr}
		}
	}()
	var raw net.Conn
	var err error
	if c.Server {
		raw, err = l.listener.Accept()
	} else {
		raw, err = (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, c.Network, c.Address)
	}
	if err != nil {
		return fmt.Errorf("connect device peer: %w", err)
	}
	defer func() { returnErr = errors.Join(returnErr, closeConn(raw)) }()
	stop := context.AfterFunc(ctx, func() {
		if err := closeConn(raw); err != nil {
			log.Printf("vmctl device transport: warning: %v", err)
		}
	})
	defer stop()
	var conn *tls.Conn
	if c.Server {
		conn = tls.Server(raw, tc)
	} else {
		conn = tls.Client(raw, tc)
	}
	handshakeCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	err = conn.HandshakeContext(handshakeCtx)
	cancel()
	if err != nil {
		return fmt.Errorf("authenticate device peer: %w", err)
	}
	l.mu.Lock()
	l.connected = true
	l.mu.Unlock()
	defer func() {
		l.mu.Lock()
		defer l.mu.Unlock()
		l.connected = false
		drain(l.tx)
		drain(l.rx)
	}()
	session, end := context.WithCancel(ctx)
	defer end()
	readErr := make(chan error, 1)
	go func() { readErr <- l.read(session, conn) }()
	defer func() {
		end()
		returnErr = errors.Join(returnErr, closeConn(raw))
		if readErr != nil {
			returnErr = errors.Join(returnErr, <-readErr)
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-readErr:
			readErr = nil
			return err
		case data := <-l.tx:
			if err := conn.SetWriteDeadline(time.Now().Add(5 * time.Second)); err != nil {
				return fmt.Errorf("set device write deadline: %w", err)
			}
			frame := make([]byte, 4+len(data))
			binary.BigEndian.PutUint32(frame, uint32(len(data))) // #nosec G115 -- TrySend enforces the 4096-byte maximum before queueing this message.
			copy(frame[4:], data)
			if _, err := conn.Write(frame); err != nil {
				return fmt.Errorf("write device message: %w", err)
			}
		}
	}
}

func drain(queue chan []byte) {
	for {
		select {
		case <-queue:
		default:
			return
		}
	}
}

func (l *Link) read(ctx context.Context, conn net.Conn) error {
	for {
		var header [4]byte
		if _, err := io.ReadFull(conn, header[:]); err != nil {
			return fmt.Errorf("read device frame: %w", err)
		}
		size := binary.BigEndian.Uint32(header[:])
		if size == 0 || size > MaxMessage {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device peer sent an invalid frame length"}
		}
		data := make([]byte, size)
		if _, err := io.ReadFull(conn, data); err != nil {
			return fmt.Errorf("read device payload: %w", err)
		}
		select {
		case l.rx <- data:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}
