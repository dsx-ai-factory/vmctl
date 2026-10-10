// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package firmware

import (
	"context"
	"errors"
	"sync/atomic"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

// Boot resolves shared local state on a worker, independent of firmware peers.
// Its published snapshot is immutable until the attachment is recreated.
type Boot struct {
	current  atomic.Pointer[control.Configuration]
	done     chan struct{}
	stopped  chan struct{}
	cancel   context.CancelFunc
	err      error // published by closing done
	reported bool  // frontend/close owner only
}

func (b *Boot) Start(filesystem device.FileSystem, parameters control.BootParameters, port string, notifier device.Notifier) error {
	if b.done != nil {
		return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "mlx5 boot configuration is already loading"}
	}
	ctx, cancel := context.WithCancel(context.Background())
	b.cancel, b.done = cancel, make(chan struct{})
	b.stopped = make(chan struct{})
	go func() {
		defer close(b.stopped)
		c, err := control.LoadBootConfiguration(ctx, filesystem, parameters)
		if err != nil {
			b.err = &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "mlx5 boot configuration could not be loaded",
				Fields: []diagnostic.Field{{Label: "device port", Value: port}}, Cause: err}
		} else {
			b.current.Store(&c)
		}
		close(b.done)
		if notifier != nil {
			notifier.Notify()
		}
	}()
	return nil
}

func (b *Boot) Available() (*control.Configuration, bool) {
	c := b.current.Load()
	return c, c != nil
}

func (b *Boot) Check() error {
	if b.done == nil || b.reported {
		return nil
	}
	select {
	case <-b.done:
		b.reported = true
		return b.err
	default:
		return nil
	}
}

func (b *Boot) Close() error {
	if b.cancel == nil {
		return nil
	}
	b.cancel()
	<-b.stopped
	if errors.Is(b.err, context.Canceled) {
		b.reported = true
		return nil
	}
	return b.Check()
}
