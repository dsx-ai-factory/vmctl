// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/nvidia-dev/vmctl/internal/bootselection"
	"github.com/nvidia-dev/vmctl/internal/domain"
)

// unifyBootSelections changes only the selection representation. It preserves
// accepted intent IDs, runtime generations, lifetimes and backing files, so an
// interrupted launch resumes its existing image instead of consuming a new one.
func unifyBootSelections(ctx context.Context, tx *sql.Tx) error {
	for _, table := range []struct{ name, read, update string }{
		{"machine_boot_settings", "SELECT machine_id,lifetime,option_json FROM machine_boot_settings", "UPDATE machine_boot_settings SET option_json=? WHERE machine_id=?"},
		{"machine_boot_intents", "SELECT machine_id,lifetime,option_json FROM machine_boot_intents", "UPDATE machine_boot_intents SET option_json=? WHERE machine_id=?"},
	} {
		rows, err := tx.QueryContext(ctx, table.read)
		if err != nil {
			return fmt.Errorf("read boot selections from %s: %w", table.name, err)
		}
		type update struct{ machine, option string }
		var updates []update
		for rows.Next() {
			var machine, lifetime, raw string
			if err := rows.Scan(&machine, &lifetime, &raw); err != nil {
				return closeRows(err, rows)
			}
			var legacy struct {
				Source string          `json:"source"`
				Media  json.RawMessage `json:"media"`
				Device *struct {
					ID        string `json:"id"`
					DeviceID  string `json:"device_id"`
					Port      string `json:"port"`
					BindingID string `json:"binding_id"`
					Epoch     string `json:"epoch"`
					SHA256    string `json:"sha256"`
					SizeBytes int64  `json:"size_bytes"`
				} `json:"device_media"`
			}
			if err := json.Unmarshal([]byte(raw), &legacy); err != nil {
				return closeRows(fmt.Errorf("decode boot selection for %s: %w", machine, err), rows)
			}
			if legacy.Source != "device_media" && legacy.Device == nil {
				continue
			}
			if legacy.Source != "device_media" || legacy.Device == nil || len(legacy.Media) != 0 && string(legacy.Media) != "null" {
				return closeRows(fmt.Errorf("ambiguous legacy boot selection for %s", machine), rows)
			}
			d := legacy.Device
			option := domain.BootOption{Source: domain.BootMedia, Media: &domain.MediaBootSelection{MediaID: d.ID, SHA256: d.SHA256, SizeBytes: d.SizeBytes, OwnerDevice: &domain.DeviceMediaOwner{DeviceID: d.DeviceID, Port: d.Port, BindingID: d.BindingID, Epoch: d.Epoch}}}
			if err := bootselection.ValidateSetting(domain.BootSetting{ID: machine, Lifetime: lifetime, Option: option}); err != nil {
				return closeRows(fmt.Errorf("validate migrated boot selection for %s: %w", machine, err), rows)
			}
			encoded, err := json.Marshal(option)
			if err != nil {
				return closeRows(err, rows)
			}
			updates = append(updates, update{machine, string(encoded)})
		}
		if err := closeRows(rows.Err(), rows); err != nil {
			return err
		}
		for _, u := range updates {
			if _, err := tx.ExecContext(ctx, table.update, u.option, u.machine); err != nil {
				return fmt.Errorf("migrate boot selection for %s: %w", u.machine, err)
			}
		}
	}
	return nil
}
