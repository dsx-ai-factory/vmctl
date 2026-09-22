// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/state"
)

func TestUncertainMediaBootKeepsInspectionAvailableWithoutReplay(t *testing.T) {
	for _, restarting := range []bool{false, true} {
		t.Run(fmt.Sprint(restarting), func(t *testing.T) {
			store := state.MustNew(t.TempDir())
			defer func() {
				if err := store.Close(); err != nil {
					t.Error(err)
				}
			}()
			machine := domain.Machine{ID: "target", Name: "node", State: domain.MachineStopped,
				Runtime:          &domain.Runtime{Generation: "uncertain", Phase: domain.RuntimeLaunching, PIDFile: "/runtime/qemu.pid", QMPPath: "/runtime/qmp.sock"},
				MediaBootAttempt: &domain.MediaBootAttempt{Selection: domain.MediaBootSelection{MediaID: "installer", BMCID: "bmc", SHA256: strings.Repeat("a", 64)}, Generation: "uncertain", State: domain.MediaBootUncertain}}
			if restarting {
				machine.Restart = &domain.MachineRestart{}
			}
			if err := store.Add(t.Context(), machine); err != nil {
				t.Fatal(err)
			}
			reconciler := machineRecovery{Store: store,
				Restart: func(context.Context, string) error { return errors.New("uncertain boot must not be restarted") },
				Alive: func(domain.Machine) (bool, error) {
					return false, errors.New("uncertain locator must remain available for explicit ForceOff")
				}}
			if err := reconciler.Reconcile(t.Context()); err != nil {
				t.Fatal(err)
			}
			if err := reconciler.ReconcileMachine(t.Context(), machine.ID); err != nil {
				t.Fatal(err)
			}
			saved, err := store.Resolve(t.Context(), machine.ID)
			if err != nil {
				t.Fatal(err)
			}
			if saved.Runtime == nil || saved.Runtime.Generation != "uncertain" || saved.PendingMediaBoot != nil || saved.MediaBootAttempt.State != domain.MediaBootUncertain {
				t.Fatalf("uncertain state changed: %#v", saved)
			}
		})
	}
}
