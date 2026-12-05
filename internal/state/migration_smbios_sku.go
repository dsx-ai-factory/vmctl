// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package state

import (
	"context"
	"database/sql"
)

// Earlier NVOS builds already stored the SKU in this column.
func migrateSMBIOSSKU(ctx context.Context, tx *sql.Tx) error {
	present, err := tableColumnExists(ctx, tx, "machines", "smbios_sku")
	if err != nil || present {
		return err
	}
	_, err = tx.ExecContext(ctx, "ALTER TABLE machines ADD COLUMN smbios_sku TEXT NOT NULL DEFAULT ''")
	return err
}
