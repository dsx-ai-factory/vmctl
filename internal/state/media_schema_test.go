// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"database/sql"
	"reflect"
	"testing"
)

// RShim must use the released schema, not migrate earlier drafts of this PR.
func TestMediaStoreLeavesExistingSchemaUnchanged(t *testing.T) {
	dir := t.TempDir()
	db := openStoreAtMigrationVersion(t, dir, 50)
	before := schemaDefinitions(t, db)
	closeTestResource(t, db)
	store := MustNew(dir)
	t.Cleanup(func() { closeTestResource(t, store) })
	if _, err := store.ListVolumes(t.Context()); err != nil {
		t.Fatal(err)
	}
	db, err := store.database(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	version, err := readStoredSchemaVersion(t.Context(), db)
	if err != nil {
		t.Fatal(err)
	}
	if version != 50 || SchemaVersion() != 50 {
		t.Errorf("schema advanced from 50 to %d (executable %d)", version, SchemaVersion())
	}
	if after := schemaDefinitions(t, db); !reflect.DeepEqual(after, before) {
		t.Error("opening the media store changed existing schema definitions")
	}
	if backups := migrationBackups(t, dir, 50, int(version)); len(backups) != 0 {
		t.Errorf("unexpected migration backups: %v", backups)
	}
}

func schemaDefinitions(t *testing.T, db *sql.DB) []string {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), `SELECT type || ':' || name || ':' || coalesce(sql, '') FROM sqlite_master ORDER BY type, name`)
	if err != nil {
		t.Fatal(err)
	}
	defer closeTestResource(t, rows)
	var definitions []string
	for rows.Next() {
		var definition string
		if err := rows.Scan(&definition); err != nil {
			t.Fatal(err)
		}
		definitions = append(definitions, definition)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return definitions
}
