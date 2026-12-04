// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
// SPDX-License-Identifier: MIT

package app

import (
	"context"
	"testing"
	"time"

	"github.com/NVIDIA/vmctl/internal/reconcile"
	"github.com/NVIDIA/vmctl/internal/vmd"
)

// This characterizes a suspected starvation mechanism, not an end-to-end BMC
// boot failure. Keep the draft open until accepted boot intent is reproduced
// through the real power executor and the owning layer is established.
func TestObservationRepeatedlyPreemptsBackgroundAttempts(t *testing.T) {
	now := time.Unix(1000, 0)
	priority := reconcile.NewBackgroundPriority(25 * time.Millisecond)
	priority.Now = func() time.Time { return now }
	other, finishOther, _, ok := priority.BeginBackground(t.Context(), "/other-state")
	if !ok {
		t.Fatal("unrelated background operation was blocked")
	}
	defer finishOther()
	runner := prioritizedDaemonCommandRunner(func(context.Context, vmd.CommandInvocation) (int, error) {
		return 0, nil
	}, priority, nil, nil)
	for attempt := range 5 {
		background, finish, _, ok := priority.BeginBackground(t.Context(), "/boot-state")
		if !ok {
			t.Fatalf("attempt %d blocked after quiet period", attempt)
		}
		code, err := runner(t.Context(), vmd.CommandInvocation{
			StateDir: "/boot-state", Arguments: []string{"vm", "inspect", "pending-host"},
		})
		if err != nil || code != 0 {
			finish()
			t.Fatalf("observation failed: exit %d, %v", code, err)
		}
		if background.Err() == nil {
			finish()
			t.Fatal("expected current dispatcher to preempt this background attempt")
		}
		finish()
		if other.Err() != nil {
			t.Fatal("observation preempted a different state directory")
		}
		now = now.Add(time.Second)
	}
}
