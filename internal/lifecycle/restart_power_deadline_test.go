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
)

type powerDeadlineStore struct {
	*state.Store
	operation domain.PowerOperation
}

func (s powerDeadlineStore) PowerOperation(context.Context, string) (domain.PowerOperation, error) {
	return s.operation, nil
}

type deadlineShutdownBackend struct {
	fakeBackend
	deadline time.Time
}

func (b *deadlineShutdownBackend) Stop(ctx context.Context, _ domain.Machine) error {
	b.deadline, _ = ctx.Deadline()
	return context.DeadlineExceeded
}

func TestRestartShutdownRecoveryRetainsPowerOperationDeadline(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	machine := domain.Machine{ID: "target", Name: "target", State: domain.MachineRunning,
		Runtime: &domain.Runtime{Generation: "original", Phase: domain.RuntimeCleaning},
		Restart: &domain.MachineRestart{PowerOperationID: "power-operation"}}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	started := time.Now().Add(-4 * time.Minute)
	runtime := &deadlineShutdownBackend{}
	service := NewMachineService(powerDeadlineStore{Store: store, operation: domain.PowerOperation{
		Status: domain.PowerOperationRunning, Phase: "waiting_shutdown", UpdatedAt: started,
	}}, nil, runtime, nil)
	if _, err := service.shutdownRestartRuntime(t.Context(), machine); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown error = %v", err)
	}
	want := started.Add(service.transitions.config().GracefulShutdownTimeout)
	if !runtime.deadline.Equal(want) {
		t.Fatalf("physical recovery reset shutdown deadline: got %s, want %s", runtime.deadline, want)
	}
}
