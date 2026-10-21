// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package lifecycle

import (
	"context"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

// checkBootIntent is an execution fence, not consumption of the selection.
func (s transitionService) checkBootIntent(ctx context.Context, machine domain.Machine, intentID string) error {
	current, err := s.Store.Resolve(ctx, machine.ID)
	if err != nil {
		return err
	}
	if current.BootIntent == nil || current.BootIntent.ID != intentID || current.Runtime == nil || machine.Runtime == nil || current.Runtime.Generation != machine.Runtime.Generation || current.Runtime.Phase != domain.RuntimeLaunching {
		return stateRace("resume boot", &current, "the accepted boot intent and launch generation")
	}
	return s.validateDeviceBoot(ctx, current, false)
}
