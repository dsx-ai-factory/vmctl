// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package deviceboot applies device attachment authority to shared media volumes.
// File import, integrity checks, quotas and cleanup use the common media services.
package deviceboot

import (
	"context"
	"io"
	"time"

	"github.com/nvidia-dev/vmctl/internal/bootselection"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	vmmedia "github.com/nvidia-dev/vmctl/internal/media"
	vmvolume "github.com/nvidia-dev/vmctl/internal/volume"
)

type Store interface {
	vmmedia.Store
	ValidateDeviceBootMedia(context.Context, string, domain.DeviceBootSelection) error
}

type Service struct{ Store Store }

func NewService(store Store) Service { return Service{Store: store} }

// Import runs under the powered-off target's operation claim. The shared
// importer checks the explicit stream commit before publishing a ready volume.
func (s Service) Import(ctx context.Context, owner domain.DeviceBootMedia, source io.Reader) (domain.DeviceBootSelection, error) {
	id, err := identifier.New()
	if err != nil {
		return domain.DeviceBootSelection{}, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device boot media identity cannot be created", Cause: err}
	}
	owner.ID = id
	if err := bootselection.ValidateDeviceMedia(owner.DeviceBootSelection); err != nil {
		return domain.DeviceBootSelection{}, err
	}
	v, err := vmvolume.NewService(s.Store).Import(ctx, domain.Volume{
		ID: id, Name: "device-boot-" + id, Type: domain.VolumeTypeMedia,
		Phase: domain.VolumeCreating, SizeBytes: owner.SizeBytes, ContentSHA256: owner.SHA256,
		OwnerTargetID: owner.TargetID, CreatedAt: time.Now().UTC(),
		OwnerDevice: &domain.DeviceMediaOwner{DeviceID: owner.DeviceID, Port: owner.Port, BindingID: owner.BindingID, Epoch: owner.Epoch},
	}, source)
	if err != nil {
		return domain.DeviceBootSelection{}, err
	}
	return v.DeviceBootMedia().DeviceBootSelection, nil
}

func (s Service) Validate(ctx context.Context, target string, selection domain.DeviceBootSelection) error {
	if err := s.Store.ValidateDeviceBootMedia(ctx, target, selection); err != nil {
		return err
	}
	_, err := vmvolume.NewService(s.Store).ValidateMedia(ctx, selection.ID)
	return err
}

func (s Service) Path(ctx context.Context, target string, selection domain.DeviceBootSelection) (string, error) {
	if err := s.Store.ValidateDeviceBootMedia(ctx, target, selection); err != nil {
		return "", err
	}
	media, err := vmvolume.NewService(s.Store).ResolveMedia(ctx, selection.ID)
	if err != nil {
		return "", err
	}
	return media.Path, nil
}

// DestroyOwnedByMachine removes only this target's device-owned media, leaving
// any BMC-owned media to its own policy. The caller holds the target claim.
func (s Service) DestroyOwnedByMachine(ctx context.Context, target string) error {
	volumes, err := s.Store.ListMediaVolumesOwnedByMachine(ctx, target)
	if err != nil {
		return err
	}
	service := vmvolume.NewService(s.Store)
	for _, v := range volumes {
		if v.OwnerDevice != nil && v.OwnerTargetID == target {
			if _, err := service.DestroyDeviceMedia(ctx, target, v.ID); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s Service) Reconcile(ctx context.Context) error {
	return vmmedia.NewService(s.Store).Reconcile(ctx)
}
