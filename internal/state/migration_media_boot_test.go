// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/internal/domain"
)

func TestMediaBootMigrationPreservesPendingAndAcceptedSelections(t *testing.T) {
	dir := t.TempDir()
	db := openStoreAtMigrationVersion(t, dir, 52)
	legacy := `{"source":"device_media","device_media":{"id":"image","device_id":"board","port":"chip","binding_id":"binding","epoch":"epoch","sha256":"` + strings.Repeat("a", 64) + `","size_bytes":512}}`
	bmc := `{"source":"media","media":{"media_id":"iso","bmc_id":"bmc","sha256":"` + strings.Repeat("b", 64) + `"}}`
	for _, id := range []string{"device", "bmc-target", "disk"} {
		if err := insertMachine(t.Context(), db, domain.Machine{ID: id, Name: id, State: domain.MachineStopped}); err != nil {
			t.Fatal(err)
		}
	}
	for id, option := range map[string]string{"device": legacy, "bmc-target": bmc, "disk": `{"source":"disk"}`} {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO machine_boot_settings VALUES(?,?,?,?)`, id, "pending-"+id, "once", option); err != nil {
			t.Fatal(err)
		}
		if _, err := db.ExecContext(t.Context(), `INSERT INTO machine_boot_intents(machine_id,intent_id,original_generation,selection_id,lifetime,option_json,force,accelerator,obstruction) VALUES(?,?,?,?,?,?,1,'kvm','preserve obstruction')`, id, "accepted-"+id, "existing-generation", "reserved-"+id, "once", option); err != nil {
			t.Fatal(err)
		}
	}
	closeTestResource(t, db)
	store := MustNew(dir)
	t.Cleanup(func() { closeTestResource(t, store) })
	machine, err := store.Resolve(t.Context(), "device")
	if err != nil {
		t.Fatal(err)
	}
	want := domain.BootOption{Source: domain.BootMedia, Media: &domain.MediaBootSelection{MediaID: "image", SHA256: strings.Repeat("a", 64), SizeBytes: 512, OwnerDevice: &domain.DeviceMediaOwner{DeviceID: "board", Port: "chip", BindingID: "binding", Epoch: "epoch"}}}
	if !reflect.DeepEqual(machine.BootSetting.Option, want) || !reflect.DeepEqual(machine.BootIntent.Option, want) {
		t.Fatalf("selections changed: %+v %+v", machine.BootSetting, machine.BootIntent)
	}
	if machine.BootSetting.ID != "pending-device" || machine.BootIntent.ID != "accepted-device" || machine.BootIntent.SettingID != "reserved-device" || machine.BootIntent.OriginalGeneration != "existing-generation" || !machine.BootIntent.Force || machine.BootIntent.Accelerator != "kvm" || machine.BootIntent.Obstruction != "preserve obstruction" {
		t.Fatalf("intent identity lost: %+v", machine.BootIntent)
	}
	db, err = store.database(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"machine_boot_settings", "machine_boot_intents"} {
		for id, expected := range map[string]string{"bmc-target": bmc, "disk": `{"source":"disk"}`} {
			var got string
			if err := db.QueryRowContext(t.Context(), `SELECT option_json FROM `+table+` WHERE machine_id=?`, id).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != expected {
				t.Fatalf("%s %s changed: %s", table, id, got)
			}
		}
		var got string
		if err := db.QueryRowContext(t.Context(), `SELECT option_json FROM `+table+` WHERE machine_id='device'`).Scan(&got); err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal([]byte(got), &fields); err != nil {
			t.Fatal(err)
		}
		if _, old := fields["device_media"]; old {
			t.Fatalf("legacy option persisted: %s", got)
		}
	}
}

func TestMediaBootMigrationRejectsAmbiguousOrIncompleteLegacySelection(t *testing.T) {
	for _, raw := range []string{
		`{"source":"device_media"}`,
		`{"source":"disk","device_media":{}}`,
		`{"source":"device_media","media":{},"device_media":{}}`,
		`{"source":"device_media","device_media":{"id":"image"}}`,
	} {
		t.Run(raw, func(t *testing.T) {
			dir := t.TempDir()
			db := openStoreAtMigrationVersion(t, dir, 52)
			if err := insertMachine(t.Context(), db, domain.Machine{ID: "target", Name: "target", State: domain.MachineStopped}); err != nil {
				t.Fatal(err)
			}
			if _, err := db.ExecContext(t.Context(), `INSERT INTO machine_boot_settings VALUES('target','pending','once',?)`, raw); err != nil {
				t.Fatal(err)
			}
			tx, err := db.BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			migrationErr := unifyBootSelections(t.Context(), tx)
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			if migrationErr == nil {
				t.Fatal("invalid selection migrated")
			}
			var got string
			if err := db.QueryRowContext(t.Context(), `SELECT option_json FROM machine_boot_settings WHERE machine_id='target'`).Scan(&got); err != nil {
				t.Fatal(err)
			}
			if got != raw {
				t.Fatal("failed migration changed saved selection")
			}
			closeTestResource(t, db)
		})
	}
}
