// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"errors"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
)

// EnsureDeviceOn rechecks scoped authority under the same machine claim used
// by start, shutdown, restart and removal. The caller also holds its stack claim.
func (s MachineService) EnsureDeviceOn(ctx context.Context, target string, authorize func(context.Context) error) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(id string) (domain.Machine, error) {
		if authorize == nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "device power authorization is unavailable"}
		}
		if err := authorize(ctx); err != nil {
			return domain.Machine{}, err
		}
		machine, err := s.store.Resolve(ctx, id)
		if err != nil {
			return domain.Machine{}, err
		}
		if pending, ok := s.store.(interface {
			ActivePowerOperation(context.Context, string) (domain.PowerOperation, error)
		}); ok {
			_, err := pending.ActivePowerOperation(ctx, id)
			if err == nil {
				return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device power request conflicts with an active management operation"}
			}
			if !errors.Is(err, identifier.ErrNotFound) {
				return domain.Machine{}, err
			}
		}
		if machine.BootIntent != nil || machine.Runtime != nil && machine.Runtime.Phase != domain.RuntimeRunning {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device power request conflicts with a machine transition"}
		}
		if machine.State == domain.MachineRunning || machine.State == domain.MachineFrozen {
			return machine, nil
		}
		return s.start(ctx, id)
	})
}
