// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build recoverytest

package recoverymatrix

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/action"
)

type testFixture struct{ state int }

func TestExerciseDiscoversAndChecksRecoveryActions(t *testing.T) {
	Exercise(t, Scenario[*testFixture]{
		New: func(*testing.T) *testFixture { return &testFixture{} },
		Run: func(ctx context.Context, fixture *testFixture) error {
			if fixture.state == 0 {
				err := action.Do(ctx, "publish test state", func() error {
					fixture.state = 1
					return nil
				})
				if err != nil {
					cleanupErr := action.Do(context.WithoutCancel(ctx), "roll back test state", func() error {
						fixture.state = 0
						return nil
					})
					return errors.Join(err, cleanupErr)
				}
			}
			return action.Do(ctx, "commit test state", func() error {
				fixture.state = 2
				return nil
			})
		},
		Verify: func(t *testing.T, fixture *testFixture) {
			t.Helper()
			if fixture.state != 2 {
				t.Fatalf("state = %d, want 2", fixture.state)
			}
		},
		WantPlan: []string{"publish test state", "commit test state"},
	})
}

func TestExerciseAppliesConfiguredDeadlineToEveryAttempt(t *testing.T) {
	const timeout = 250 * time.Millisecond
	Exercise(t, Scenario[*testFixture]{
		New:            func(*testing.T) *testFixture { return &testFixture{} },
		AttemptTimeout: timeout,
		Run: func(ctx context.Context, fixture *testFixture) error {
			assertAttemptDeadline(t, ctx, timeout)
			return action.Do(ctx, "set test state", func() error {
				fixture.state = 1
				return nil
			})
		},
		Recover: func(ctx context.Context, fixture *testFixture) error {
			assertAttemptDeadline(t, ctx, timeout)
			fixture.state = 1
			return nil
		},
		Verify: func(t *testing.T, fixture *testFixture) {
			t.Helper()
			if fixture.state != 1 {
				t.Fatalf("state = %d, want 1", fixture.state)
			}
		},
	})
}

func TestRunAttemptCancelsBlockedOperationAtDeadline(t *testing.T) {
	const timeout = 25 * time.Millisecond
	err := runAttempt(t.Context(), timeout, NewRecorder(), struct{}{}, func(ctx context.Context, _ struct{}) error {
		<-ctx.Done()
		return ctx.Err()
	}, false)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("blocked recovery attempt error = %v, want context deadline exceeded", err)
	}
}

func assertAttemptDeadline(t *testing.T, ctx context.Context, timeout time.Duration) {
	t.Helper()
	deadline, ok := ctx.Deadline()
	if !ok {
		t.Fatal("recovery attempt context has no deadline")
	}
	remaining := time.Until(deadline)
	if remaining <= 0 || remaining > timeout {
		t.Fatalf("recovery attempt deadline remaining = %s, want within (0, %s]", remaining, timeout)
	}
}
