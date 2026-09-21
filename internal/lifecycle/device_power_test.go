// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package lifecycle

import (
	"context"
	"errors"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
	"testing"
)

func TestEnsureDeviceOnPreservesRunningAndPaused(t *testing.T) {
	for _, power := range []domain.MachineState{domain.MachineRunning, domain.MachineFrozen} {
		t.Run(string(power), func(t *testing.T) {
			store := state.MustNew(t.TempDir())
			t.Cleanup(func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			})
			m := domain.Machine{ID: "chip", Name: "chip", State: power}
			if err := store.Add(t.Context(), m); err != nil {
				t.Fatal(err)
			}
			// A nil backend makes any accidental start or unpause fail immediately.
			s := NewMachineService(store, nil, nil, nil)
			authorized := false
			got, err := s.EnsureDeviceOn(t.Context(), m.ID, func(context.Context) error { authorized = true; return nil })
			if err != nil || got.State != power || !authorized {
				t.Fatalf("got=%+v authorized=%v error=%v", got, authorized, err)
			}
			revoked := errors.New("revoked")
			if _, err := s.EnsureDeviceOn(t.Context(), m.ID, func(context.Context) error { return revoked }); !errors.Is(err, revoked) {
				t.Fatalf("revocation=%v", err)
			}
		})
	}
}
