// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"

	toolssh "github.com/awrenn/vm/internal/clients/ssh"
	"github.com/awrenn/vm/internal/diagnostic"
	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/probe"
	"github.com/awrenn/vm/internal/readiness"
	"github.com/awrenn/vm/internal/state"
)

func newProbeReadinessFactory(dialer readiness.Dialer) ReadinessFactory {
	return func(store *state.Store, emit EmitEvent) WaitMachineReady {
		return func(waitCtx, saveCtx context.Context, machine domain.Machine) error {
			runner := probe.Runner{Providers: map[string]probe.Provider{
				"ssh":         probe.SSHProvider{Dialer: dialer, StateDir: store.Dir(), SSH: toolssh.NewLive(nil, nil, nil)},
				"guest-agent": probe.GuestAgentProvider{},
				"http":        probe.HTTPProvider{Dialer: dialer},
				"cloud-init":  probe.CloudInitProvider{},
			}}
			if emit != nil {
				runner.Warn = func(err error) error {
					return emit(waitCtx, Event{Kind: EventWarning, Err: err})
				}
			}
			observation, waitErr := runner.Wait(waitCtx, machine, "readiness")
			if saveErr := saveProbeObservation(saveCtx, store, machine.ID, observation); saveErr != nil {
				return saveErr
			}
			return waitErr
		}
	}
}

func saveProbeObservation(ctx context.Context, store *state.Store, target string, observation domain.ProbeObservation) error {
	_, err := store.Update(ctx, target, func(machine *domain.Machine) error {
		if machine.Runtime == nil || observation.BootID != machine.Runtime.BootID {
			return &diagnostic.Error{
				Code: diagnostic.CodeConflict, Summary: "probe result is stale",
				Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}, {Label: "probe", Value: observation.Kind}, {Label: "reason", Value: "machine runtime changed during the probe"}},
				Hint:   "run the probe again",
			}
		}
		copy := observation
		copy.Detail = probe.BoundDetail(copy.Detail)
		if observation.Kind == "health" {
			machine.HealthObservation = &copy
		} else {
			machine.ReadinessObservation = &copy
		}
		return nil
	})
	return err
}
