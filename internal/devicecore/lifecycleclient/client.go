// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package lifecycleclient connects native attachments to their scoped daemon services.
package lifecycleclient

import (
	"context"
	"errors"
	"net"
	"os"
	"slices"
	"sync"
	"syscall"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/lifecyclewire"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

// Open waits for the device's scoped service to become active. The returned
// connection is owned by the native attachment; there is no external worker.
func Open(ctx context.Context, config lifecyclewire.Configuration) (_ device.LifecycleServices, returnErr error) {
	var conn net.Conn
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		var err error
		conn, err = (&net.Dialer{}).DialContext(ctx, "unix", config.Socket)
		if err == nil {
			break
		}
		if !errors.Is(err, syscall.ENOENT) && !errors.Is(err, syscall.ECONNREFUSED) {
			return nil, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device lifecycle service cannot be reached", Cause: err}
		}
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-ticker.C:
		}
	}
	c := &client{conn: conn, stream: lifecyclewire.New(conn, conn)}
	hello, err := c.call(ctx, lifecyclewire.Message{Method: "attach", Port: config.Port, Generation: config.Generation})
	if err != nil {
		return nil, errors.Join(err, c.Close())
	}
	if hello.Version != 1 || hello.Activation == "" || hello.Ports[config.Port].ID == "" {
		return nil, errors.Join(&diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "device lifecycle service returned an invalid attachment"}, c.Close())
	}
	c.ports, c.activation = hello.Ports, hello.Activation
	return c, nil
}
func (c *client) ActivationID() string { return c.activation }
func (c *client) Close() error {
	c.closeOnce.Do(func() {
		if err := c.conn.Close(); err != nil {
			c.closeErr = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device lifecycle connection cannot be closed", Cause: err}
		}
	})
	return c.closeErr
}

type client struct {
	activation string
	closeOnce  sync.Once
	closeErr   error
	once       sync.Once
	gate       chan struct{}
	conn       net.Conn
	stream     *lifecyclewire.Stream
	ports      map[string]lifecyclewire.Port
	failed     error
}

func (c *client) call(ctx context.Context, request lifecyclewire.Message) (_ lifecyclewire.Message, returnErr error) {
	c.once.Do(func() { c.gate = make(chan struct{}, 1) })
	select {
	case <-ctx.Done():
		return lifecyclewire.Message{}, ctx.Err()
	case c.gate <- struct{}{}:
	}
	defer func() { <-c.gate }()
	if err := ctx.Err(); err != nil {
		return lifecyclewire.Message{}, err
	}
	if c.failed != nil {
		return lifecyclewire.Message{}, c.failed
	}
	interrupted := make(chan error, 1)
	stop := context.AfterFunc(ctx, func() { interrupted <- c.conn.SetDeadline(time.Now()) })
	defer func() {
		if !stop() {
			returnErr = errors.Join(returnErr, <-interrupted)
		}
		if err := c.conn.SetDeadline(time.Time{}); err != nil {
			returnErr = errors.Join(returnErr, err)
		}
		if ctx.Err() != nil {
			returnErr = errors.Join(ctx.Err(), returnErr)
			c.failed = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device lifecycle capability connection was interrupted", Cause: returnErr}
		}
		if returnErr != nil && diagnostic.Primary(returnErr) == nil {
			returnErr = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device lifecycle capability request failed", Cause: returnErr}
		}
	}()
	if deadline, ok := ctx.Deadline(); ok {
		if err := c.conn.SetDeadline(deadline); err != nil {
			return lifecyclewire.Message{}, err
		}
	}
	if err := c.stream.Send(request); err != nil {
		c.failed = err
		return lifecyclewire.Message{}, err
	}
	response, err := c.stream.Receive()
	if err != nil {
		c.failed = err
		return response, err
	}
	if response.Failure != nil {
		return response, &diagnostic.Error{Code: response.Failure.Code, Summary: response.Failure.Message}
	}
	return response, nil
}
func (c *client) grant(port, grant string) error {
	if !slices.Contains(c.ports[port].Grants, grant) {
		return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "device lifecycle attachment capability is not granted", Fields: []diagnostic.Field{{Label: "port", Value: port}, {Label: "capability", Value: grant}}}
	}
	return nil
}
func (c *client) Observer(port string) (device.MachineObserver, error) {
	if err := c.grant(port, "observe"); err != nil {
		return nil, err
	}
	return observer{c, port}, nil
}
func (c *client) Power(port string) (device.PowerControl, error) {
	if err := c.grant(port, "ensure_on"); err != nil {
		return nil, err
	}
	return power{c, port}, nil
}

type observer struct {
	client *client
	port   string
}

func (o observer) ID() device.AttachmentID { return o.client.ports[o.port].ID }
func (o observer) Observe(ctx context.Context) (device.LifecycleStream, error) {
	r, err := o.client.call(ctx, lifecyclewire.Message{Method: "observe", Port: o.port})
	if err != nil {
		return nil, err
	}
	watchCtx, cancel := context.WithCancel(ctx)
	return &observation{observer: o, initial: &r.Event, revision: r.Event.Revision, ctx: watchCtx, cancel: cancel}, nil
}

type observation struct {
	ctx      context.Context
	cancel   context.CancelFunc
	observer observer
	initial  *device.LifecycleEvent
	revision uint64
	mu       sync.Mutex
	closed   bool
}

func (s *observation) Next(ctx context.Context) (device.LifecycleEvent, error) {
	callCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	ctx = callCtx
	if err := ctx.Err(); err != nil {
		return device.LifecycleEvent{}, err
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return device.LifecycleEvent{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device lifecycle observation is closed", Cause: os.ErrClosed}
	}
	first := s.initial
	s.initial = nil
	s.mu.Unlock()
	if first != nil {
		return *first, nil
	}
	r, err := s.observer.client.call(ctx, lifecyclewire.Message{Method: "next", Port: s.observer.port, After: s.revision})
	if err != nil {
		return device.LifecycleEvent{}, err
	}
	s.revision = r.Event.Revision
	return r.Event, nil
}
func (s *observation) Close() error {
	s.mu.Lock()
	s.closed = true
	s.cancel()
	s.mu.Unlock()
	return nil
}

type power struct {
	client *client
	port   string
}

func (p power) EnsureOn(ctx context.Context, id string) (device.PowerOperation, error) {
	_, err := p.client.call(ctx, lifecyclewire.Message{Method: "ensure_on", Port: p.port, RequestID: id})
	if err != nil {
		return nil, err
	}
	return operation{p, id}, nil
}

type operation struct {
	power power
	id    string
}

func (o operation) Wait(ctx context.Context) error {
	_, err := o.power.client.call(ctx, lifecyclewire.Message{Method: "wait", Port: o.power.port, RequestID: o.id})
	return err
}
