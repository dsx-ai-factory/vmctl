// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

type gracefulShutdownOutcomeBackend struct {
	fakeBackend
	stop func(context.Context) error
}

func (b *gracefulShutdownOutcomeBackend) Stop(ctx context.Context, _ domain.Machine) error {
	return b.stop(ctx)
}

func TestStopMarksOnlyAnExpiredGracefulShutdownWait(t *testing.T) {
	controlFailure := errors.New("QMP control channel closed")
	for _, tc := range []struct {
		name       string
		cancel     bool
		stop       func(context.Context) error
		wantMarked bool
		wantError  string
	}{
		{
			name:       "guest ignores the shutdown request",
			stop:       func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
			wantMarked: true,
			wantError:  "machine operation phase timed out\n  machine: node\n  phase: graceful shutdown\n  configured timeout: 20ms\n  system error: context deadline exceeded",
		},
		{
			name: "shutdown request fails",
			stop: func(context.Context) error { return controlFailure },
		},
		{
			name:   "caller cancels the wait",
			cancel: true,
			stop:   func(ctx context.Context) error { <-ctx.Done(); return ctx.Err() },
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := state.MustNew(t.TempDir())
			t.Cleanup(func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			})
			machine := domain.Machine{
				ID: "machine-id", Name: "node", State: domain.MachineRunning,
				Runtime: &domain.Runtime{Generation: "original", Phase: domain.RuntimeRunning, QMPPath: "/original/qmp"},
			}
			if err := store.Add(t.Context(), machine); err != nil {
				t.Fatal(err)
			}
			config := vmdconfig.Default()
			config.GracefulShutdownTimeout = 20 * time.Millisecond
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			stop := tc.stop
			if tc.cancel {
				config.GracefulShutdownTimeout = time.Minute
				stop = func(stopCtx context.Context) error {
					cancel()
					return tc.stop(stopCtx)
				}
			}
			service := NewMachineService(store, nil, &gracefulShutdownOutcomeBackend{stop: stop}, nil, config)
			_, err := service.Stop(ctx, "node")
			if err == nil {
				t.Fatal("Stop succeeded, want the shutdown failure")
			}
			if marked := errors.Is(err, ErrGracefulShutdownTimeout); marked != tc.wantMarked {
				t.Fatalf("graceful shutdown timeout marked = %t, want %t: %v", marked, tc.wantMarked, err)
			}
			// Marking must not change the rendered diagnostic.
			if tc.wantError != "" && err.Error() != tc.wantError {
				t.Fatalf("Stop error =\n%s\nwant\n%s", err, tc.wantError)
			}
		})
	}
}
