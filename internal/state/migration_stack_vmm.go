// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package state

import (
	"context"
	"database/sql"
	"fmt"
)

// Released migration 75 added machine_ipmi. The VMM preview used the same
// number for vmm_build_id, so Goose will skip the IPMI migration on those
// databases. Supply the missing schema without replacing either setting.
func migrateStackVMMBuildID(ctx context.Context, tx *sql.Tx) error {
	hasPin, err := tableColumnExists(ctx, tx, "stack_registrations", "vmm_build_id")
	if err != nil {
		return fmt.Errorf("inspect stack VMM build ID column: %w", err)
	}
	if hasPin {
		if _, err := tx.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS machine_ipmi (
 machine_id TEXT PRIMARY KEY REFERENCES machines(id) ON DELETE CASCADE
)`); err != nil {
			return fmt.Errorf("add machine IPMI settings to VMM preview database: %w", err)
		}
		return nil
	}
	if _, err := tx.ExecContext(ctx, "ALTER TABLE stack_registrations ADD COLUMN vmm_build_id TEXT"); err != nil {
		return fmt.Errorf("add stack VMM build ID column: %w", err)
	}
	return nil
}
