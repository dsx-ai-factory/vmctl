// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package state

import (
	"context"
	"database/sql"

	"github.com/nvidia-dev/vmctl/internal/bootselection"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
)

func (s *Store) ListDeviceBootMedia(ctx context.Context) ([]domain.DeviceBootMedia, error) {
	return readStore(ctx, s, func(r sqlRunner) ([]domain.DeviceBootMedia, error) { return listDeviceBootMedia(ctx, r) })
}
func listDeviceBootMedia(ctx context.Context, r sqlRunner) ([]domain.DeviceBootMedia, error) {
	volumes, err := listVolumes(ctx, r)
	if err != nil {
		return nil, err
	}
	var result []domain.DeviceBootMedia
	for _, v := range volumes {
		if v.OwnerDevice != nil {
			result = append(result, v.DeviceBootMedia())
		}
	}
	return result, nil
}

func validateDeviceBootOwner(ctx context.Context, r sqlRunner, m domain.DeviceBootMedia) error {
	if err := bootselection.ValidateDeviceMedia(m.DeviceBootSelection); err != nil {
		return err
	}
	devices, err := listDevices(ctx, r)
	if err != nil {
		return err
	}
	for _, d := range devices {
		if d.ID != m.DeviceID || d.LifecycleEpoch != m.Epoch || m.Epoch == "" || d.Phase != "ready" {
			continue
		}
		if err := rejectStackTeardown(ctx, r, d.Stack); err != nil {
			return err
		}
		for _, p := range d.Ports {
			if p.Name == m.Port && p.BindingID == m.BindingID && p.MachineID == m.TargetID && d.AllowsOperation(p, "boot") {
				return nil
			}
		}
	}
	return &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "device boot media authority is unavailable", Fields: []diagnostic.Field{{Label: "device ID", Value: m.DeviceID}, {Label: "port", Value: m.Port}, {Label: "target machine", Value: m.TargetID}}}
}
func (s *Store) ValidateDeviceBootMedia(ctx context.Context, target string, selection domain.DeviceBootSelection) error {
	_, err := readStore(ctx, s, func(r sqlRunner) (struct{}, error) {
		media, err := listDeviceBootMedia(ctx, r)
		if err != nil {
			return struct{}{}, err
		}
		for _, m := range media {
			if m.DeviceBootSelection == selection && m.TargetID == target && m.Phase == "ready" {
				return struct{}{}, validateDeviceBootOwner(ctx, r, m)
			}
		}
		return struct{}{}, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "selected device boot media is unavailable", Fields: []diagnostic.Field{{Label: "media ID", Value: selection.ID}, {Label: "target machine", Value: target}}}
	})
	return err
}

// BeginDeviceMediaVolumeRemoval runs under the target operation claim. Cleanup
// can remove revoked ownership, but cannot remove an active runtime's backing file.
func (s *Store) BeginDeviceMediaVolumeRemoval(ctx context.Context, target, id string) (domain.Volume, error) {
	var selected domain.Volume
	err := s.write(ctx, "register device media deletion intent", func(r *sql.Conn) error {
		volumes, err := listVolumes(ctx, r)
		if err != nil {
			return err
		}
		for _, v := range volumes {
			if v.ID != id || v.OwnerDevice == nil || v.OwnerTargetID != target {
				continue
			}
			var stopped bool
			if err := r.QueryRowContext(ctx, `SELECT state = 'stopped'
                AND NOT EXISTS(SELECT 1 FROM machine_runtimes WHERE machine_id = machines.id)
                AND NOT EXISTS(SELECT 1 FROM machine_boot_intents WHERE machine_id = machines.id)
                FROM machines WHERE id = ?`, target).Scan(&stopped); err != nil {
				return err
			}
			if !stopped || v.AttachedMachineID != "" {
				return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device boot media cannot be removed while its target is active", Fields: []diagnostic.Field{{Label: "target machine", Value: target}, {Label: "volume", Value: id}}}
			}
			if _, err := r.ExecContext(ctx, `UPDATE volumes SET phase = 'deleting' WHERE id = ?`, id); err != nil {
				return err
			}
			v.Phase = domain.VolumeDeleting
			selected = v
			return nil
		}
		return resourceLookupError("device boot media", id, "ID", "volume list", identifier.ErrNotFound)
	})
	return selected, err
}
