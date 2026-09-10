// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

// DetachConfigDrive leaves the disk file intact and omits it from future boots.
func (s MachineService) DetachConfigDrive(ctx context.Context, target string) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(id string) (domain.Machine, error) {
		return s.store.Update(ctx, id, func(machine *domain.Machine) error {
			if machine.State != domain.MachineStopped || machine.Runtime != nil {
				return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "configuration drive can only be detached from a stopped machine"}
			}
			machine.ConfigDrivePath = ""
			return nil
		})
	})
}
