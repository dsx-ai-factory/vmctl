// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package reconcile

import (
	"bytes"
	"context"
	"errors"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/logging"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

func TestBackgroundServiceCoalescesQueuedRequestsByStateDirectory(t *testing.T) {
	first := vmdconfig.Default()
	second := first
	second.ReconciliationTimeout = 47 * time.Millisecond
	var mu sync.Mutex
	var opened []string
	var received []vmdconfig.VMDConfig
	var closed int
	ctx, cancel := context.WithCancel(t.Context())
	service := NewBackgroundService(func(directory string, config vmdconfig.VMDConfig) (StartupRuntime, error) {
		mu.Lock()
		opened = append(opened, directory)
		received = append(received, config)
		mu.Unlock()
		return StartupRuntime{
			Reconcile: func(context.Context) error {
				mu.Lock()
				count := len(opened)
				mu.Unlock()
				if count == 2 {
					cancel()
				}
				return nil
			},
			Close: func() error {
				mu.Lock()
				closed++
				mu.Unlock()
				return nil
			},
		}, nil
	})
	service.Request("/state/b", first)
	service.Request("/state/a", first)
	service.Request("/state/a", second)

	if err := service.Run(ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !reflect.DeepEqual(opened, []string{"/state/a", "/state/b"}) {
		t.Fatalf("opened directories = %#v", opened)
	}
	if len(received) != 2 || received[0] != second || received[1] != first {
		t.Fatalf("received configurations = %#v", received)
	}
	if closed != 2 {
		t.Fatalf("closed runtimes = %d, want 2", closed)
	}
}

func TestBackgroundServiceCoalescesSignalsWhileDirectoryIsRunning(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	var mu sync.Mutex
	runs := 0
	service := NewBackgroundService(func(string, vmdconfig.VMDConfig) (StartupRuntime, error) {
		return StartupRuntime{Reconcile: func(ctx context.Context) error {
			mu.Lock()
			runs++
			current := runs
			mu.Unlock()
			if current == 1 {
				close(started)
				select {
				case <-release:
				case <-ctx.Done():
					return ctx.Err()
				}
			} else {
				cancel()
			}
			return nil
		}}, nil
	})
	service.Request("/state/project", vmdconfig.Default())
	done := make(chan error, 1)
	go func() { done <- service.Run(ctx) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("first reconciliation did not start")
	}
	service.Request("/state/project", vmdconfig.Default())
	service.Request("/state/project", vmdconfig.Default())
	close(release)
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("background service did not stop")
	}
	mu.Lock()
	defer mu.Unlock()
	if runs != 2 {
		t.Fatalf("reconciliation runs = %d, want 2", runs)
	}
}

func TestBackgroundServiceRejectsMissingRuntimeFactory(t *testing.T) {
	service := NewBackgroundService(nil)
	if err := service.Run(t.Context()); err == nil {
		t.Fatal("Run() error = nil")
	}
}

func TestBackgroundServiceDoesNotWarnWhenDaemonCancellationStopsReconciliation(t *testing.T) {
	started := make(chan struct{})
	service := NewBackgroundService(func(string, vmdconfig.VMDConfig) (StartupRuntime, error) {
		return StartupRuntime{Reconcile: func(ctx context.Context) error {
			close(started)
			<-ctx.Done()
			return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "saved state cannot be read", Cause: ctx.Err()}
		}}, nil
	})
	var output bytes.Buffer
	logger, err := logging.New(&output, logging.LevelWarn)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(logging.WithLogger(t.Context(), logger))
	service.Request("/state/project", vmdconfig.Default())
	done := make(chan error, 1)
	go func() { done <- service.Run(ctx) }()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("reconciliation did not start")
	}
	cancel()
	select {
	case err := <-done:
		if err != nil && !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("background service did not stop")
	}
	if output.Len() != 0 {
		t.Fatalf("shutdown log = %q, want no warning", output.String())
	}
}
