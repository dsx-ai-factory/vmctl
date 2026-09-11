// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/nvidia-dev/vmctl/internal/domain"
)

func syncMachineMediaBoot(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	var reserved *domain.MediaBootSelection
	if machine.Restart != nil {
		reserved = machine.Restart.MediaBoot
	}
	if machine.PendingMediaBoot == nil && reserved == nil && machine.MediaBootAttempt == nil {
		_, err := r.ExecContext(ctx, `DELETE FROM machine_media_boot WHERE machine_id = ?`, machine.ID)
		return err
	}
	if err := validateMachineMediaBoot(machine); err != nil {
		return err
	}
	pending, err := encodeOptionalJSON(machine.PendingMediaBoot)
	if err != nil {
		return err
	}
	restart, err := encodeOptionalJSON(reserved)
	if err != nil {
		return err
	}
	attempt, err := encodeOptionalJSON(machine.MediaBootAttempt)
	if err != nil {
		return err
	}
	_, err = r.ExecContext(ctx, `INSERT INTO machine_media_boot
        (machine_id, pending_json, restart_json, attempt_json) VALUES (?, ?, ?, ?)
        ON CONFLICT(machine_id) DO UPDATE SET pending_json = excluded.pending_json,
        restart_json = excluded.restart_json, attempt_json = excluded.attempt_json`,
		machine.ID, pending, restart, attempt)
	return err
}

func hydrateMachineMediaBoot(ctx context.Context, r sqlRunner, machine *domain.Machine) error {
	var pending, restart, attempt sql.NullString
	err := r.QueryRowContext(ctx, `SELECT pending_json, restart_json, attempt_json
        FROM machine_media_boot WHERE machine_id = ?`, machine.ID).Scan(&pending, &restart, &attempt)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := decodeOptionalJSON(pending, &machine.PendingMediaBoot); err != nil {
		return stateDecodeError(err)
	}
	if restart.Valid {
		if machine.Restart == nil {
			return stateDecodeError(errors.New("media boot reservation has no restart"))
		}
		if err := decodeOptionalJSON(restart, &machine.Restart.MediaBoot); err != nil {
			return stateDecodeError(err)
		}
	}
	if err := decodeOptionalJSON(attempt, &machine.MediaBootAttempt); err != nil {
		return stateDecodeError(err)
	}
	return validateMachineMediaBoot(*machine)
}

func validateMachineMediaBoot(machine domain.Machine) error {
	selections := []*domain.MediaBootSelection{machine.PendingMediaBoot}
	if machine.PendingMediaBoot != nil && machine.PendingBootOnceNetwork {
		return stateDecodeError(errors.New("pending media and network boot selections conflict"))
	}
	if machine.Restart != nil {
		selections = append(selections, machine.Restart.MediaBoot)
		if machine.Restart.MediaBoot != nil && machine.Restart.BootOnceNetwork {
			return stateDecodeError(errors.New("reserved media and network boot selections conflict"))
		}
	}
	if attempt := machine.MediaBootAttempt; attempt != nil {
		selections = append(selections, &attempt.Selection)
		if attempt.Generation == "" || (attempt.State != domain.MediaBootUncertain && attempt.State != domain.MediaBootStarted) {
			return stateDecodeError(errors.New("media boot attempt is invalid"))
		}
	}
	for _, selection := range selections {
		if selection == nil {
			continue
		}
		if selection.MediaID == "" || selection.BMCID == "" || len(selection.SHA256) != 64 {
			return stateDecodeError(fmt.Errorf("machine %q media boot identity is incomplete", machine.Name))
		}
		for _, c := range selection.SHA256 {
			if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
				return stateDecodeError(errors.New("media boot content digest is invalid"))
			}
		}
	}
	return nil
}
