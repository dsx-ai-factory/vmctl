// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

//go:build recoverytest

package recoverymatrix

import (
	"context"
	"errors"
	"testing"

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
