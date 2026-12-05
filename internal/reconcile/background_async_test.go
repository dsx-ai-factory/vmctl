// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package reconcile

import (
	"context"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/vmdconfig"
)

func TestBackgroundShutdownJoinsExactRuntimeCleanup(t *testing.T) {
	started := make(chan struct{})
	closing := make(chan struct{})
	releaseClose := make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	defer close(releaseClose)
	service := NewBackgroundService(func(string, vmdconfig.VMDConfig) (StartupRuntime, error) {
		return StartupRuntime{
			ReconcileMachine: func(ctx context.Context, _ string) error {
				close(started)
				<-ctx.Done()
				return ctx.Err()
			},
			Close: func() error {
				close(closing)
				<-releaseClose
				return nil
			},
		}, nil
	})
	done := make(chan error, 1)
	go func() { done <- service.Run(ctx) }()
	service.RequestMachine("/state/project", vmdconfig.Default(), "machine-a")
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("exact reconciliation did not start")
	}
	cancel()
	select {
	case <-closing:
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not cancel exact reconciliation")
	}
	select {
	case err := <-done:
		t.Fatalf("Run returned before runtime cleanup finished: %v", err)
	case <-time.After(20 * time.Millisecond):
	}
	releaseClose <- struct{}{}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("shutdown did not join exact reconciliation")
	}
}
