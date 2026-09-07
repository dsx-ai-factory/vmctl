// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/identifier"
)

var (
	ErrVolumeExists = errors.New("volume name already exists")
	ErrVolumeInUse  = errors.New("volume is attached to a machine")
)

const volumeColumns = `v.id, v.name, v.path, v.size_bytes, v.phase, v.stack, v.created_at,
COALESCE(m.id, ''), COALESCE(m.name, '')`

func (s *Store) ListVolumes(ctx context.Context) ([]domain.Volume, error) {
	return readStore(ctx, s, func(r sqlRunner) ([]domain.Volume, error) {
		return listVolumes(ctx, r)
	})
}

func listVolumes(ctx context.Context, r sqlRunner) ([]domain.Volume, error) {
	rows, err := r.QueryContext(ctx, `SELECT `+volumeColumns+`
FROM volumes v
LEFT JOIN machine_volume_attachments a ON a.volume_id = v.id
LEFT JOIN machines m ON m.id = a.machine_id
ORDER BY v.created_at, v.id`)
	if err != nil {
		return nil, fmt.Errorf("query volumes: %w", err)
	}
	var volumes []domain.Volume
	for rows.Next() {
		volume, scanErr := scanVolume(rows)
		if scanErr != nil {
			return nil, closeRows(scanErr, rows)
		}
		volumes = append(volumes, volume)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("close volume rows: %w", err)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("read volumes: %w", err)
	}
	return volumes, nil
}

func scanVolume(row scanner) (domain.Volume, error) {
	var volume domain.Volume
	var phase, createdAt string
	if err := row.Scan(&volume.ID, &volume.Name, &volume.Path, &volume.SizeBytes, &phase,
		&volume.Stack, &createdAt, &volume.AttachedMachineID, &volume.AttachedMachineName); err != nil {
		return volume, stateDecodeError(fmt.Errorf("decode volume row: %w", err))
	}
	volume.Phase = domain.VolumePhase(phase)
	if volume.Phase != domain.VolumeCreating && volume.Phase != domain.VolumeReady && volume.Phase != domain.VolumeDeleting {
		return volume, stateDecodeError(fmt.Errorf("decode volume %q phase %q", volume.Name, phase))
	}
	var err error
	volume.CreatedAt, err = parseTime(createdAt)
	if err != nil {
		return volume, stateDecodeError(fmt.Errorf("decode volume %q creation time: %w", volume.Name, err))
	}
	return volume, nil
}

func (s *Store) ResolveVolume(ctx context.Context, target string) (domain.Volume, error) {
	volumes, err := s.ListVolumes(ctx)
	if err != nil {
		return domain.Volume{}, err
	}
	candidates := make([]identifier.Candidate, 0, len(volumes))
	for _, volume := range volumes {
		candidates = append(candidates, identifier.Candidate{ID: volume.ID, Name: volume.Name})
	}
	candidate, err := identifier.Resolve(target, candidates)
	if err != nil {
		return domain.Volume{}, resourceLookupError("volume", target, "ID", "volume list", err)
	}
	for _, volume := range volumes {
		if volume.ID == candidate.ID {
			return volume, nil
		}
	}
	return domain.Volume{}, resourceLookupError("volume", target, "ID", "volume list", identifier.ErrNotFound)
}

func (s *Store) AddVolume(ctx context.Context, volume domain.Volume) error {
	return s.write(ctx, "register volume creation intent", func(conn *sql.Conn) error {
		volumes, err := listVolumes(ctx, conn)
		if err != nil {
			return err
		}
		for _, existing := range volumes {
			if existing.Name == volume.Name {
				return &diagnostic.Error{
					Code: diagnostic.CodeConflict, Summary: "volume name is already in use",
					Fields: []diagnostic.Field{{Label: "requested name", Value: volume.Name}, {Label: "existing volume", Value: fmt.Sprintf("%s (%s)", existing.Name, shortReference(existing.ID))}},
					Hint:   "choose a different volume name", Cause: ErrVolumeExists,
				}
			}
		}
		_, err = conn.ExecContext(ctx, `INSERT INTO volumes
(id, name, path, size_bytes, phase, stack, created_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
			volume.ID, volume.Name, volume.Path, volume.SizeBytes, string(volume.Phase), volume.Stack, formatTime(volume.CreatedAt))
		if err != nil {
			return fmt.Errorf("add volume %q: %w", volume.Name, err)
		}
		return nil
	})
}

func (s *Store) CompareAndSwapVolumePhase(ctx context.Context, id string, expected, desired domain.VolumePhase) (domain.Volume, error) {
	var result domain.Volume
	err := s.write(ctx, "update volume state", func(conn *sql.Conn) error {
		updated, err := conn.ExecContext(ctx, `UPDATE volumes SET phase = ? WHERE id = ? AND phase = ?`, desired, id, expected)
		if err != nil {
			return fmt.Errorf("update volume phase: %w", err)
		}
		rows, err := updated.RowsAffected()
		if err != nil {
			return fmt.Errorf("inspect volume phase update: %w", err)
		}
		if rows != 1 {
			return identifier.ErrNotFound
		}
		volumes, err := listVolumes(ctx, conn)
		if err != nil {
			return err
		}
		for _, volume := range volumes {
			if volume.ID == id {
				result = volume
				return nil
			}
		}
		return identifier.ErrNotFound
	})
	return result, err
}

// BeginVolumeRemoval atomically proves that no machine references the volume
// and records deletion intent before filesystem mutation starts.
func (s *Store) BeginVolumeRemoval(ctx context.Context, target string) (domain.Volume, error) {
	var selected domain.Volume
	err := s.write(ctx, "register volume deletion intent", func(conn *sql.Conn) error {
		volumes, err := listVolumes(ctx, conn)
		if err != nil {
			return err
		}
		candidates := make([]identifier.Candidate, 0, len(volumes))
		for _, volume := range volumes {
			candidates = append(candidates, identifier.Candidate{ID: volume.ID, Name: volume.Name})
		}
		candidate, err := identifier.Resolve(target, candidates)
		if err != nil {
			return resourceLookupError("volume", target, "ID", "volume list", err)
		}
		for _, volume := range volumes {
			if volume.ID != candidate.ID {
				continue
			}
			if volume.AttachedMachineID != "" {
				return &diagnostic.Error{
					Code: diagnostic.CodeConflict, Summary: "volume cannot be deleted while attached to a machine",
					Fields: []diagnostic.Field{{Label: "volume", Value: volume.Name}, {Label: "attached machine", Value: volume.AttachedMachineName}},
					Hint:   "destroy the attached machine before deleting the volume", Cause: ErrVolumeInUse,
				}
			}
			selected = volume
			if volume.Phase == domain.VolumeDeleting {
				return nil
			}
			if _, err := conn.ExecContext(ctx, `UPDATE volumes SET phase = ? WHERE id = ?`, domain.VolumeDeleting, volume.ID); err != nil {
				return fmt.Errorf("record volume deletion intent: %w", err)
			}
			selected.Phase = domain.VolumeDeleting
			return nil
		}
		return identifier.ErrNotFound
	})
	return selected, err
}

func (s *Store) RemoveDeletingVolume(ctx context.Context, id string) error {
	return s.write(ctx, "remove volume state", func(conn *sql.Conn) error {
		result, err := conn.ExecContext(ctx, `DELETE FROM volumes WHERE id = ? AND phase = ?`, id, domain.VolumeDeleting)
		if err != nil {
			return fmt.Errorf("remove volume state: %w", err)
		}
		rows, err := result.RowsAffected()
		if err != nil {
			return fmt.Errorf("inspect volume state removal: %w", err)
		}
		if rows != 1 {
			return identifier.ErrNotFound
		}
		return nil
	})
}
