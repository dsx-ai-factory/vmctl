// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package controller

import (
	"context"
	"errors"
	"github.com/nvidia-dev/vmctl/internal/controllerwire"
	"net"
	"testing"
)

func TestScopedCapabilitiesAndInterruptedStream(t *testing.T) {
	left, right := net.Pipe()
	defer func() {
		if err := left.Close(); err != nil {
			t.Error(err)
		}
		if err := right.Close(); err != nil {
			t.Error(err)
		}
	}()
	c := &client{conn: left, stream: controllerwire.New(left, left), ports: map[string]controllerwire.Port{"host": {ID: "host-id", Grants: []string{"observe"}}}}
	if _, err := c.Observer("host"); err != nil {
		t.Fatal(err)
	}
	_, err := c.Power("host")
	want := "controller attachment capability is not granted\n  port: host\n  capability: ensure_on"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	requestRead := make(chan error, 1)
	go func() { wire := controllerwire.New(right, right); _, err := wire.Receive(); requestRead <- err }()
	finished := make(chan error, 1)
	go func() { _, err := c.call(ctx, controllerwire.Message{Method: "next", Port: "host"}); finished <- err }()
	if err := <-requestRead; err != nil {
		t.Fatal(err)
	}
	cancel()
	if err := <-finished; !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel error=%v", err)
	}
	// No second request may consume a late reply from the canceled request.
	if _, err := c.call(t.Context(), controllerwire.Message{Method: "observe", Port: "host"}); err == nil {
		t.Fatal("interrupted connection was reused")
	}
}

func TestQueuedCapabilityCallCanBeCanceled(t *testing.T) {
	c := &client{}
	c.once.Do(func() { c.gate = make(chan struct{}, 1) })
	c.gate <- struct{}{}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := c.call(ctx, controllerwire.Message{}); done <- err }()
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("queued cancellation=%v", err)
	}
}
