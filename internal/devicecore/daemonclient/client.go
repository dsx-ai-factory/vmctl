// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package daemonclient supplies scoped vmd capabilities to native attachments.
package daemonclient

import (
	"context"
	"errors"
	"net"
	"slices"
	"sync"

	"github.com/nvidia-dev/vmctl/internal/deviceipc"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

type Client struct {
	conn      net.Conn
	wire      *deviceipc.Stream
	chips     []string
	observe   bool
	events    chan device.HostEvent
	replies   chan deviceipc.Message
	done      chan struct{}
	gate      chan struct{}
	watchMu   sync.Mutex
	watching  bool
	closeOnce sync.Once
	closeErr  error
	err       error // published by closing done
}

// Open authenticates one runtime attachment. It never reconnects or replays
// power requests: a new attachment is a new policy lifetime.
func Open(ctx context.Context, config deviceipc.Configuration) (_ *Client, returnErr error) {
	conn, err := (&net.Dialer{}).DialContext(ctx, "unixpacket", config.Socket)
	if err != nil {
		return nil, failure("device daemon cannot be reached", err)
	}
	c := &Client{conn: conn, wire: deviceipc.New(conn), events: make(chan device.HostEvent, 32), replies: make(chan deviceipc.Message, 1), done: make(chan struct{}), gate: make(chan struct{}, 1)}
	interrupt := deviceipc.Interrupt(ctx, conn)
	defer func() {
		returnErr = errors.Join(returnErr, interrupt(), ctx.Err())
		if returnErr != nil {
			returnErr = errors.Join(returnErr, c.closeTransport())
		}
	}()
	if err := c.wire.Send(deviceipc.Message{Version: deviceipc.DaemonProtocolVersion, Operation: deviceipc.Operation, Device: &config.Attachment}); err != nil {
		return nil, err
	}
	hello, err := c.wire.Receive()
	if err != nil {
		return nil, errors.Join(ctx.Err(), err)
	}
	if err := hello.Error.Err(); err != nil {
		return nil, err
	}
	if hello.Method != "attached" {
		return nil, failure("device daemon returned an invalid attachment", nil)
	}
	c.chips, c.observe = hello.Chips, hello.Observe
	go c.read()
	return c, nil
}

func (c *Client) read() {
	var result error
	defer func() { c.err = errors.Join(result, c.closeTransport()); close(c.done) }()
	for {
		m, err := c.wire.Receive()
		if err != nil {
			result = err
			return
		}
		switch m.Method {
		case "host":
			if !c.observe || (m.Event != device.HostPowerOn && m.Event != device.HostReset) {
				result = failure("device daemon returned an invalid host event", nil)
				return
			}
			select {
			case c.events <- m.Event:
			default:
				result = failure("device host event queue is full", nil)
				return
			}
		case "ensure_on":
			select {
			case c.replies <- m:
			default:
				result = failure("device daemon returned an unexpected power response", nil)
				return
			}
		case "ended":
			result = m.Error.Err()
			if result == nil {
				result = failure("device host observation ended", nil)
			}
			return
		default:
			result = failure("device daemon returned an unsupported message", nil)
			return
		}
	}
}

func (c *Client) closeTransport() error {
	c.closeOnce.Do(func() {
		if err := c.conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			c.closeErr = failure("device daemon connection cannot be closed", err)
		}
	})
	return c.closeErr
}
func (c *Client) Close() error {
	err := c.closeTransport()
	<-c.done
	return err
}

func (c *Client) Chip(port string) (device.ChipPower, error) {
	if !slices.Contains(c.chips, port) {
		return nil, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "device chip power is not granted", Fields: []diagnostic.Field{{Label: "port", Value: port}}}
	}
	return chip{c, port}, nil
}

func (c *Client) WatchHost(ctx context.Context, notify func(context.Context, device.HostEvent) error) (returnErr error) {
	c.watchMu.Lock()
	if c.watching || !c.observe || notify == nil {
		c.watchMu.Unlock()
		return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "device host observation is unavailable"}
	}
	c.watching = true
	c.watchMu.Unlock()
	defer func() { returnErr = errors.Join(returnErr, c.Close()) }()
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-c.done:
			return c.err
		case event := <-c.events:
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := notify(ctx, event); err != nil {
				return err
			}
		}
	}
}

type chip struct {
	client *Client
	port   string
}

func (p chip) EnsureOn(ctx context.Context) (returnErr error) {
	c := p.client
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.err
	case c.gate <- struct{}{}:
	}
	defer func() { <-c.gate }()
	if err := ctx.Err(); err != nil {
		return err
	}
	interrupt := deviceipc.Interrupt(ctx, c.conn)
	defer func() {
		returnErr = errors.Join(returnErr, interrupt())
		if ctx.Err() != nil {
			returnErr = errors.Join(ctx.Err(), returnErr, c.Close())
		}
	}()
	if err := c.wire.Send(deviceipc.Message{Method: "ensure_on", Port: p.port}); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-c.done:
		return c.err
	case m := <-c.replies:
		return m.Error.Err()
	}
}

func failure(summary string, cause error) error {
	return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: summary, Cause: cause}
}
