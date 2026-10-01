// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

// WithCaptureMachine holds the lifecycle claim through capture and publication.
func (s MachineService) WithCaptureMachine(ctx context.Context, target string, capture func(domain.Machine) (domain.Image, error)) (domain.Image, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(id string) (domain.Image, error) {
		machine, err := s.store.Resolve(ctx, id)
		if err != nil {
			return domain.Image{}, err
		}
		if machine.State != domain.MachineRunning && machine.State != domain.MachineFrozen {
			return domain.Image{}, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "image capture requires a running or frozen machine", Fields: []diagnostic.Field{{Label: "machine", Value: machine.Name}}}
		}
		return capture(machine)
	})
}
