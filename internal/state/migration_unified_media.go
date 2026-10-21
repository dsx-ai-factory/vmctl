// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// unifyMediaOwnership preserves schema-51 catalogs, including active boot
// selections. Backing files stay in place; shared volume cleanup recognizes the
// legacy device path until that image is replaced or its target is destroyed.
func unifyMediaOwnership(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, `
CREATE TABLE unified_media_volumes (
    volume_id TEXT PRIMARY KEY REFERENCES volumes(id) ON DELETE CASCADE,
    content_sha256 TEXT NOT NULL CHECK(length(content_sha256)=64 AND content_sha256 NOT GLOB '*[^0-9a-f]*'),
    bmc_machine_id TEXT,
    target_machine_id TEXT NOT NULL REFERENCES machines(id) ON DELETE RESTRICT,
    device_id TEXT REFERENCES virtual_devices(id) ON DELETE RESTRICT,
    device_port TEXT,
    device_binding_id TEXT,
    device_epoch TEXT,
    FOREIGN KEY (bmc_machine_id, target_machine_id)
        REFERENCES power_bindings(bmc_machine_id, target_machine_id)
        ON UPDATE RESTRICT ON DELETE RESTRICT,
    CHECK (
        (bmc_machine_id IS NOT NULL AND bmc_machine_id <> '' AND device_id IS NULL
            AND device_port IS NULL AND device_binding_id IS NULL AND device_epoch IS NULL)
        OR
        (bmc_machine_id IS NULL AND device_id IS NOT NULL AND device_id <> ''
            AND device_port IS NOT NULL AND device_port <> ''
            AND device_binding_id IS NOT NULL AND device_binding_id <> ''
            AND device_epoch IS NOT NULL AND device_epoch <> '')
    )
);
INSERT INTO unified_media_volumes(volume_id, content_sha256, bmc_machine_id, target_machine_id)
SELECT volume_id, content_sha256, bmc_machine_id, target_machine_id FROM media_volumes;
DROP TABLE media_volumes;
ALTER TABLE unified_media_volumes RENAME TO media_volumes;
CREATE INDEX media_volumes_owner ON media_volumes(bmc_machine_id, target_machine_id, volume_id);
CREATE UNIQUE INDEX media_volumes_device_target ON media_volumes(target_machine_id) WHERE device_id IS NOT NULL;
`); err != nil {
		return fmt.Errorf("unify media ownership: %w", err)
	}
	rows, err := tx.QueryContext(ctx, `SELECT id,device_id,port,binding_id,epoch,target_id,sha256,size_bytes,phase FROM device_boot_media`)
	if err != nil {
		return fmt.Errorf("read legacy device boot media: %w", err)
	}
	type legacyMedia struct {
		id, device, port, binding, epoch, target, hash, phase string
		size                                                  int64
	}
	var media []legacyMedia
	for rows.Next() {
		var m legacyMedia
		if err := rows.Scan(&m.id, &m.device, &m.port, &m.binding, &m.epoch, &m.target, &m.hash, &m.size, &m.phase); err != nil {
			return closeRows(fmt.Errorf("decode legacy device boot media: %w", err), rows)
		}
		media = append(media, m)
	}
	if err := closeRows(rows.Err(), rows); err != nil {
		return err
	}
	if len(media) > 0 {
		var databasePath string
		if err := tx.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&databasePath); err != nil {
			return fmt.Errorf("resolve legacy media state directory: %w", err)
		}
		if !filepath.IsAbs(databasePath) {
			return fmt.Errorf("legacy device boot media requires an absolute state database path: %q", databasePath)
		}
		for _, m := range media {
			if m.id == "" || m.id == "." || m.id == ".." || filepath.Base(m.id) != m.id || strings.ContainsAny(m.id, "\\\x00") {
				return fmt.Errorf("legacy device boot media identity is unsafe: %q", m.id)
			}
			path := filepath.Join(filepath.Dir(databasePath), "device-boot", m.id, "media.raw")
			if _, err := tx.ExecContext(ctx, `INSERT INTO volumes(id,name,path,size_bytes,phase,stack,created_at) VALUES(?,?,?,?,?,'',?)`, m.id, "device-boot-"+m.id, path, m.size, m.phase, formatTime(time.Now().UTC())); err != nil {
				return fmt.Errorf("migrate device boot volume %q: %w", m.id, err)
			}
			if _, err := tx.ExecContext(ctx, `INSERT INTO media_volumes(volume_id,content_sha256,target_machine_id,device_id,device_port,device_binding_id,device_epoch) VALUES(?,?,?,?,?,?,?)`, m.id, m.hash, m.target, m.device, m.port, m.binding, m.epoch); err != nil {
				return fmt.Errorf("migrate device boot owner %q: %w", m.id, err)
			}
		}
	}
	if _, err := tx.ExecContext(ctx, `DROP TABLE device_boot_media`); err != nil {
		return fmt.Errorf("remove legacy device boot media table: %w", err)
	}
	return nil
}
