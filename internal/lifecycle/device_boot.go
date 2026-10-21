// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package lifecycle

import (
	"context"
	"errors"
	"io"

	"github.com/nvidia-dev/vmctl/internal/deviceboot"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
)

// BootDeviceMedia uploads and boots one opaque image on the already powered-off
// chip. The owner is resolved by vmd, never supplied by native device code.
func (s MachineService) BootDeviceMedia(ctx context.Context, target string, authorize func(context.Context) error, owner domain.DeviceBootMedia, source io.Reader) (domain.Machine, error) {
	return withExistingMachineOperationClaim(ctx, s.store, target, func(id string) (domain.Machine, error) {
		if authorize == nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "device boot authorization is unavailable"}
		}
		if err := authorize(ctx); err != nil {
			return domain.Machine{}, err
		}
		if owner.TargetID != id {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "device boot target changed"}
		}
		machine, err := s.store.Resolve(ctx, id)
		if err != nil {
			return domain.Machine{}, err
		}
		if machine.State != domain.MachineStopped || machine.Runtime != nil || machine.BootIntent != nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device boot requires a powered-off chip without an accepted boot"}
		}
		pending, ok := s.store.(interface {
			ActivePowerOperation(context.Context, string) (domain.PowerOperation, error)
		})
		if !ok {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device boot management operation checks are unavailable"}
		}
		if _, err := pending.ActivePowerOperation(ctx, id); err == nil {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device boot conflicts with an active management operation"}
		} else if !errors.Is(err, identifier.ErrNotFound) {
			return domain.Machine{}, err
		}
		store, ok := s.store.(deviceboot.Store)
		if !ok {
			return domain.Machine{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device boot storage is unavailable"}
		}
		service := deviceboot.NewService(store)
		if err := service.DestroyOwnedByMachine(ctx, id); err != nil {
			return domain.Machine{}, err
		}
		selection, err := service.Import(ctx, owner, source)
		if err != nil {
			return domain.Machine{}, err
		}
		// Revalidate after the bounded transfer and before publishing boot intent.
		if err := authorize(ctx); err != nil {
			return domain.Machine{}, err
		}
		if _, err := s.store.Update(ctx, id, func(m *domain.Machine) error {
			if m.State != domain.MachineStopped || m.Runtime != nil || m.BootIntent != nil {
				return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device boot target changed during upload"}
			}
			m.BootSetting = &domain.BootSetting{ID: selection.ID, Lifetime: domain.BootOnce, Option: domain.BootOption{Source: domain.BootDeviceMedia, DeviceMedia: &selection}}
			return nil
		}); err != nil {
			return domain.Machine{}, err
		}
		return s.start(ctx, id)
	})
}
func (s transitionService) validateDeviceBoot(ctx context.Context, m domain.Machine, content bool) error {
	if m.BootIntent == nil || m.BootIntent.Option.DeviceMedia == nil {
		return nil
	}
	store, ok := s.Store.(deviceboot.Store)
	if !ok {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device boot storage is unavailable"}
	}
	selection := *m.BootIntent.Option.DeviceMedia
	if content {
		return deviceboot.NewService(store).Validate(ctx, m.ID, selection)
	}
	return store.ValidateDeviceBootMedia(ctx, m.ID, selection)
}
