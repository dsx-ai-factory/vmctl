// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package state

import (
	"context"
	"database/sql"
	"fmt"

	"github.com/nvidia-dev/vmctl/internal/bootselection"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

func (s *Store) ListDeviceBootMedia(ctx context.Context) ([]domain.DeviceBootMedia, error) {
	return readStore(ctx, s, func(r sqlRunner) ([]domain.DeviceBootMedia, error) { return listDeviceBootMedia(ctx, r) })
}
func listDeviceBootMedia(ctx context.Context, r sqlRunner) ([]domain.DeviceBootMedia, error) {
	rows, err := r.QueryContext(ctx, `SELECT id,device_id,port,binding_id,epoch,target_id,sha256,size_bytes,phase FROM device_boot_media ORDER BY id`)
	if err != nil {
		return nil, err
	}
	var result []domain.DeviceBootMedia
	for rows.Next() {
		var m domain.DeviceBootMedia
		if err := rows.Scan(&m.ID, &m.DeviceID, &m.Port, &m.BindingID, &m.Epoch, &m.TargetID, &m.SHA256, &m.SizeBytes, &m.Phase); err != nil {
			return nil, closeRows(err, rows)
		}
		result = append(result, m)
	}
	return result, closeRows(rows.Err(), rows)
}

func validateDeviceBootOwner(ctx context.Context, r sqlRunner, m domain.DeviceBootMedia) error {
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
func (s *Store) AddDeviceBootMedia(ctx context.Context, m domain.DeviceBootMedia) error {
	if err := bootselection.ValidateDeviceMedia(m.DeviceBootSelection); err != nil {
		return err
	}
	if m.Phase != "creating" || m.TargetID == "" {
		return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device boot media creation is incomplete"}
	}
	return s.write(ctx, "reserve device boot media", func(r *sql.Conn) error {
		if err := validateDeviceBootOwner(ctx, r, m); err != nil {
			return err
		}
		var count, total int64
		if err := r.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(SUM(size_bytes),0) FROM device_boot_media`).Scan(&count, &total); err != nil {
			return err
		}
		if count >= 32 || m.SizeBytes > (32<<30)-total {
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device boot media quota would be exceeded", Fields: []diagnostic.Field{{Label: "reserved bytes", Value: fmt.Sprint(total)}, {Label: "requested bytes", Value: fmt.Sprint(m.SizeBytes)}}}
		}
		_, err := r.ExecContext(ctx, `INSERT INTO device_boot_media(id,device_id,port,binding_id,epoch,target_id,sha256,size_bytes,phase) VALUES(?,?,?,?,?,?,?,?,?)`, m.ID, m.DeviceID, m.Port, m.BindingID, m.Epoch, m.TargetID, m.SHA256, m.SizeBytes, m.Phase)
		return err
	})
}
func (s *Store) CompleteDeviceBootMedia(ctx context.Context, m domain.DeviceBootMedia) error {
	return s.write(ctx, "complete device boot media", func(r *sql.Conn) error {
		if err := validateDeviceBootOwner(ctx, r, m); err != nil {
			return err
		}
		result, err := r.ExecContext(ctx, `UPDATE device_boot_media SET phase='ready' WHERE id=? AND phase='creating' AND target_id=? AND device_id=? AND port=? AND binding_id=? AND epoch=? AND sha256=? AND size_bytes=?`, m.ID, m.TargetID, m.DeviceID, m.Port, m.BindingID, m.Epoch, m.SHA256, m.SizeBytes)
		if err != nil {
			return err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return err
		}
		if n != 1 {
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device boot media changed during upload"}
		}
		return nil
	})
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

// RemoveDeviceBootMedia is called under the target's operation claim, after
// removing backing storage. Target destruction and upload recovery both use it.
func (s *Store) RemoveDeviceBootMedia(ctx context.Context, id, target string) error {
	return s.write(ctx, "remove device boot media", func(r *sql.Conn) error {
		_, err := r.ExecContext(ctx, `DELETE FROM device_boot_media WHERE id=? AND target_id=?`, id, target)
		return err
	})
}
