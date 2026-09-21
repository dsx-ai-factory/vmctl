// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

// SetStackDeviceLifecycle is called while the stack operation claim is held.
// Revocation is durable before stack stop or teardown touches a machine.
func (s *Store) SetStackDeviceLifecycle(ctx context.Context, stack string, enabled bool) error {
	epoch := ""
	if enabled {
		var err error
		epoch, err = identifier.New()
		if err != nil {
			return err
		}
	}
	return s.write(ctx, "set stack device lifecycle authority", func(r *sql.Conn) error {
		if enabled {
			if err := rejectStackTeardown(ctx, r, stack); err != nil {
				return err
			}
		}
		_, err := r.ExecContext(ctx, `UPDATE virtual_devices SET lifecycle_epoch=CASE WHEN ?='' THEN '' WHEN lifecycle_epoch='' THEN ? ELSE lifecycle_epoch END WHERE stack=?`, epoch, epoch, stack)
		return err
	})
}

func (s *Store) DeviceLifecyclePort(ctx context.Context, id, epoch, port, grant string) (domain.DevicePort, error) {
	devices, err := s.ListDevices(ctx)
	if err != nil {
		return domain.DevicePort{}, err
	}
	for _, d := range devices {
		if d.ID != id {
			continue
		}
		if d.Phase != "ready" || epoch == "" || epoch != d.LifecycleEpoch {
			break
		}
		if err := s.CheckStackActive(ctx, d.Stack); err != nil {
			return domain.DevicePort{}, err
		}
		for _, p := range d.Ports {
			if p.MachineID == "" {
				return domain.DevicePort{}, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "device lifecycle attachment was removed"}
			}
		}
		for _, p := range d.Ports {
			if p.Name == port && p.MachineID != "" && slices.Contains(p.Lifecycle, grant) {
				return p, nil
			}
		}
	}
	return domain.DevicePort{}, &diagnostic.Error{Code: diagnostic.CodePermission, Summary: "device lifecycle attachment authority is unavailable", Fields: []diagnostic.Field{{Label: "device ID", Value: id}, {Label: "port", Value: port}, {Label: "capability", Value: grant}}}
}

func (s *Store) RecordDeviceLifecycle(ctx context.Context, machine, generation, key string, kind device.LifecycleKind, power device.MachinePowerState) error {
	return s.write(ctx, "record device lifecycle", func(r *sql.Conn) error {
		_, err := r.ExecContext(ctx, `INSERT INTO device_lifecycle_events(machine_id,generation,event_key,kind,power) VALUES(?,?,?,?,?) ON CONFLICT(machine_id,event_key) DO NOTHING`, machine, generation, key, string(kind), string(power))
		return err
	})
}

// RecordDeviceLifecycleSnapshot records startup once per QEMU generation.
// Reattaching after daemon recovery records current state without fabricating
// another power-on or reset event.
func (s *Store) RecordDeviceLifecycleSnapshot(ctx context.Context, machine, generation string, power device.MachinePowerState) error {
	key, err := identifier.New()
	if err != nil {
		return err
	}
	return s.write(ctx, "record machine lifecycle snapshot", func(r *sql.Conn) error {
		var count int
		if err := r.QueryRowContext(ctx, `SELECT count(*) FROM device_lifecycle_events WHERE machine_id=? AND generation=?`, machine, generation).Scan(&count); err != nil {
			return err
		}
		kind := device.LifecycleSnapshot
		if count == 0 {
			kind = device.LifecycleStarted
		}
		if power == device.MachinePowerOff {
			kind = device.LifecycleStopped
		}
		_, err := r.ExecContext(ctx, `INSERT INTO device_lifecycle_events(machine_id,generation,event_key,kind,power) VALUES(?,?,?,?,?)`, machine, generation, key, string(kind), string(power))
		return err
	})
}

// RecordDeviceStopped captures a stopped snapshot only if the catalog still
// has no runtime and no newer observation has superseded the caller's read.
func (s *Store) RecordDeviceStopped(ctx context.Context, machine string, revision uint64) error {
	return s.write(ctx, "observe stopped machine", func(r *sql.Conn) error {
		_, err := r.ExecContext(ctx, `INSERT INTO device_lifecycle_events(machine_id,generation,event_key,kind,power)
 SELECT id,'',?,'stopped','off' FROM machines WHERE id=? AND state='stopped'
 AND NOT EXISTS(SELECT 1 FROM machine_runtimes WHERE machine_id=?)
 AND COALESCE((SELECT MAX(revision) FROM device_lifecycle_events WHERE machine_id=?),0)=?
 ON CONFLICT(machine_id,event_key) DO NOTHING`, fmt.Sprintf("stopped/%d", revision), machine, machine, machine, revision)
		return err
	})
}

// FailInterruptedDevicePower gives accepted work from a previous service a
// terminal result. The broker calls this after the previous service exits.
func (s *Store) FailInterruptedDevicePower(ctx context.Context, id string) error {
	return s.write(ctx, "finish interrupted device power operations", func(r *sql.Conn) error {
		_, err := r.ExecContext(ctx, `UPDATE device_power_requests SET status='failed',failure='device lifecycle service stopped before power operation completed' WHERE device_id=? AND status='accepted'`, id)
		return err
	})
}

func (s *Store) DeviceLifecycle(ctx context.Context, machine string, after uint64) (device.LifecycleEvent, error) {
	return readStore(ctx, s, func(r sqlRunner) (device.LifecycleEvent, error) {
		var event device.LifecycleEvent
		query := `SELECT revision,kind,power FROM device_lifecycle_events WHERE machine_id=? ORDER BY revision DESC LIMIT 1`
		args := []any{machine}
		if after != 0 {
			query = `SELECT revision,kind,power FROM device_lifecycle_events WHERE machine_id=? AND revision>? ORDER BY revision LIMIT 1`
			args = append(args, after)
		}
		err := r.QueryRowContext(ctx, query, args...).Scan(&event.Revision, &event.Kind, &event.Power)
		if errors.Is(err, sql.ErrNoRows) {
			return event, identifier.ErrNotFound
		}
		return event, err
	})
}

// AcceptDevicePower returns true only for the session that creates the request.
// Replays share its durable outcome and must not launch or cancel another worker.
func (s *Store) AcceptDevicePower(ctx context.Context, id, binding, request string) (bool, error) {
	if request == "" || len(request) > 512 {
		return false, &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device power request identity is invalid"}
	}
	var created bool
	err := s.write(ctx, "accept device power operation", func(r *sql.Conn) error {
		result, err := r.ExecContext(ctx, `INSERT INTO device_power_requests(device_id,binding_id,request_id,status) VALUES(?,?,?,'accepted') ON CONFLICT DO NOTHING`, id, binding, request)
		if err != nil {
			return err
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return err
		}
		created = rows == 1
		return nil
	})
	return created && err == nil, err
}

func (s *Store) DevicePowerResult(ctx context.Context, id, binding, request string) (bool, error) {
	type result struct{ status, failure string }
	r, err := readStore(ctx, s, func(r sqlRunner) (result, error) {
		var v result
		err := r.QueryRowContext(ctx, `SELECT status,failure FROM device_power_requests WHERE device_id=? AND binding_id=? AND request_id=?`, id, binding, request).Scan(&v.status, &v.failure)
		return v, err
	})
	if err != nil {
		return false, err
	}
	if r.status == "failed" {
		return false, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "device power operation failed", Fields: []diagnostic.Field{{Label: "failure", Value: r.failure}}}
	}
	return r.status == "succeeded", nil
}
func (s *Store) FinishDevicePower(ctx context.Context, id, binding, request string, failure error) error {
	status, detail := "succeeded", ""
	if failure != nil {
		status, detail = "failed", failure.Error()
	}
	return s.write(ctx, "finish device power operation", func(r *sql.Conn) error {
		_, err := r.ExecContext(ctx, `UPDATE device_power_requests SET status=?,failure=? WHERE device_id=? AND binding_id=? AND request_id=? AND status='accepted'`, status, detail, id, binding, request)
		return err
	})
}
