// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

func TestReconcileForTargetResolvesNamesAndPrefixes(t *testing.T) {
	store := state.MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	machine := domain.Machine{ID: "12345678-abcd", Name: "node", State: domain.MachineStopped}
	if err := store.Add(t.Context(), machine); err != nil {
		t.Fatal(err)
	}
	for _, target := range []string{machine.Name, "12345678", machine.ID} {
		t.Run(target, func(t *testing.T) {
			called := false
			application := machineApplication{config: MachineServiceConfig{
				VMDConfig: vmdconfig.Default(), ResolveMachine: store.Resolve,
				ReconcileMachine: func(ctx context.Context, id string) error {
					called = true
					_, err := store.MachineByID(ctx, id)
					return err
				},
			}}
			if err := application.reconcileForTarget(t.Context(), target); err != nil {
				t.Fatal(err)
			}
			if !called {
				t.Fatal("target was not reconciled")
			}
		})
	}
}
