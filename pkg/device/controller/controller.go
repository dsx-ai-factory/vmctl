// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package controller hosts logical device workers independently of guest PCI functions.
package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/nvidia-dev/vmctl/internal/controllerwire"
	"github.com/nvidia-dev/vmctl/internal/deviceartifact"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

// Services contains only capabilities assigned to this logical device.
type Services interface {
	Observer(port string) (device.MachineObserver, error)
	Power(port string) (device.PowerControl, error)
}
type RunFunc func(context.Context, string, Services) error

// Main writes device.json with no arguments. The daemon invokes worker mode
// with a private inherited socket; it does not grant general daemon access.
func Main(ctx context.Context, name string, ports []string, run RunFunc) (returnErr error) {
	defer func() {
		if returnErr != nil && diagnostic.Primary(returnErr) == nil {
			returnErr = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "controller execution failed", Cause: returnErr}
		}
	}()
	d := domain.DeviceDescriptor{ABI: 2, Name: name, Controller: true, Ports: make(map[string]device.PCIInterface)}
	for _, p := range ports {
		d.Ports[p] = device.PCIInterface{}
	}
	if err := deviceartifact.ValidateDescriptor(d); err != nil {
		return err
	}
	if run == nil || len(d.Ports) != len(ports) {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "controller requires a runner and distinct ports"}
	}
	if len(os.Args) == 1 {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(d); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "controller descriptor cannot be written", Cause: err}
		}
		return nil
	}
	if len(os.Args) != 2 || os.Args[1] != "--vmctl-controller" {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "controller must be launched by vmctl"}
	}
	f := os.NewFile(3, "controller")
	if f == nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "controller capability connection is missing"}
	}
	conn, err := net.FileConn(f)
	closeErr := f.Close()
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "controller capability connection cannot be opened", Cause: errors.Join(err, closeErr)}
	}
	defer func() { returnErr = errors.Join(returnErr, conn.Close()) }()
	if closeErr != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "controller inherited descriptor cannot be closed", Cause: closeErr}
	}
	client := &client{conn: conn, stream: controllerwire.New(conn, conn)}
	hello, err := client.stream.Receive()
	if err != nil {
		return err
	}
	if hello.Version != 1 || hello.Activation == "" || len(hello.Ports) != len(ports) {
		return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "controller launch does not match its descriptor"}
	}
	for _, p := range ports {
		if hello.Ports[p].ID == "" {
			return &diagnostic.Error{Code: diagnostic.CodeCorrupt, Summary: "controller launch is missing a declared port"}
		}
	}
	client.ports = hello.Ports
	return run(ctx, hello.Activation, client)
}

type client struct {
	once   sync.Once
	gate   chan struct{}
	conn   net.Conn
	stream *controllerwire.Stream
	ports  map[string]controllerwire.Port
	failed error
}

func (c *client) call(ctx context.Context, request controllerwire.Message) (_ controllerwire.Message, returnErr error) {
	c.once.Do(func() { c.gate = make(chan struct{}, 1) })
	select {
	case <-ctx.Done():
		return controllerwire.Message{}, ctx.Err()
	case c.gate <- struct{}{}:
	}
	defer func() { <-c.gate }()
	if err := ctx.Err(); err != nil {
		return controllerwire.Message{}, err
	}
	if c.failed != nil {
		return controllerwire.Message{}, c.failed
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
			c.failed = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "controller capability connection was interrupted", Cause: returnErr}
		}
		if returnErr != nil && diagnostic.Primary(returnErr) == nil {
			returnErr = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "controller capability request failed", Cause: returnErr}
		}
	}()
	if deadline, ok := ctx.Deadline(); ok {
		if err := c.conn.SetDeadline(deadline); err != nil {
			return controllerwire.Message{}, err
		}
	}
	if err := c.stream.Send(request); err != nil {
		c.failed = err
		return controllerwire.Message{}, err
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
		return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "controller attachment capability is not granted", Fields: []diagnostic.Field{{Label: "port", Value: port}, {Label: "capability", Value: grant}}}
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
	r, err := o.client.call(ctx, controllerwire.Message{Method: "observe", Port: o.port})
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
		return device.LifecycleEvent{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "controller observation is closed", Cause: os.ErrClosed}
	}
	first := s.initial
	s.initial = nil
	s.mu.Unlock()
	if first != nil {
		return *first, nil
	}
	r, err := s.observer.client.call(ctx, controllerwire.Message{Method: "next", Port: s.observer.port, After: s.revision})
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
	_, err := p.client.call(ctx, controllerwire.Message{Method: "ensure_on", Port: p.port, RequestID: id})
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
	_, err := o.power.client.call(ctx, controllerwire.Message{Method: "wait", Port: o.power.port, RequestID: o.id})
	return err
}
