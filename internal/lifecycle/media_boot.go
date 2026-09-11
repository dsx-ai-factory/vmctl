// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package lifecycle

import (
	"context"

	"github.com/nvidia-dev/vmctl/internal/bootselection"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

func (s transitionService) commitMediaBootAttempt(ctx context.Context, machine domain.Machine, change transitionChange, selection domain.MediaBootSelection) error {
	_, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if current.Runtime == nil || machine.Runtime == nil || current.Runtime.Generation != machine.Runtime.Generation ||
			current.Runtime.Phase != domain.RuntimeLaunching || current.State != domain.MachineStopped {
			return stateRace("commit media boot", current, "the paused launch generation")
		}
		if err := bootselection.ValidateMedia(*current, selection); err != nil {
			return err
		}
		if change.operation == operationRestart {
			if current.Restart == nil || current.Restart.MediaBoot == nil || *current.Restart.MediaBoot != selection {
				return stateRace("commit media boot", current, "the reserved media boot selection")
			}
			restart := *current.Restart
			restart.MediaBoot = nil
			current.Restart = &restart
		} else {
			if current.PendingMediaBoot == nil || *current.PendingMediaBoot != selection {
				return stateRace("commit media boot", current, "the pending media boot selection")
			}
			current.PendingMediaBoot = nil
		}
		current.MediaBootAttempt = &domain.MediaBootAttempt{Selection: selection, Generation: current.Runtime.Generation, State: domain.MediaBootUncertain}
		return nil
	})
	return err
}
