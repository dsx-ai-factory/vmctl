// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/nvidia-dev/vmctl/internal/domain"
)

func TestUnifiedMediaMigrationPreservesOwnersFilesAndBootIntent(t *testing.T) {
	dir := t.TempDir()
	db := openStoreAtMigrationVersion(t, dir, 51)
	selection := domain.MediaBootSelection{MediaID: "device-image", OwnerDevice: &domain.DeviceMediaOwner{DeviceID: "board", Port: "chip", BindingID: "binding", Epoch: "epoch"}, SHA256: strings.Repeat("a", 64), SizeBytes: 5}
	intent := &domain.BootIntent{ID: "accepted", Lifetime: domain.BootOnce, Accelerator: "auto", Option: domain.BootOption{Source: domain.BootMedia, Media: &selection}}
	for _, id := range []string{"bmc", "bmc-target", "device-target", "interrupted-target"} {
		m := domain.Machine{ID: id, Name: id, State: domain.MachineStopped, CreatedAt: time.Unix(1, 0).UTC()}
		if id == "device-target" {
			m.BootIntent = intent
		}
		if err := insertMachine(t.Context(), db, m); err != nil {
			t.Fatal(err)
		}
	}
	// Seed the historical wire shape independently of the current domain types.
	if _, err := db.ExecContext(t.Context(), `UPDATE machine_boot_intents SET option_json=? WHERE machine_id='device-target'`, `{"source":"device_media","device_media":{"id":"device-image","device_id":"board","port":"chip","binding_id":"binding","epoch":"epoch","sha256":"`+selection.SHA256+`","size_bytes":5}}`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO power_bindings VALUES('bmc','bmc-target','2026-01-01T00:00:00Z','2026-01-01T00:00:00Z');
INSERT INTO virtual_devices(id,name,stack,build,library,descriptor) VALUES('board','board','','','','{}');
INSERT INTO volumes VALUES('bmc-image','bmc-image','/unused/bmc',5,'ready','','2026-01-01T00:00:00Z');
INSERT INTO media_volumes VALUES('bmc-image',?,'bmc','bmc-target');`, strings.Repeat("b", 64)); err != nil {
		t.Fatal(err)
	}
	for _, row := range []struct{ id, target, phase string }{{selection.MediaID, "device-target", "ready"}, {"interrupted", "interrupted-target", "creating"}} {
		if _, err := db.ExecContext(t.Context(), `INSERT INTO device_boot_media VALUES(?,'board','chip','binding','epoch',?,?,5,?)`, row.id, row.target, selection.SHA256, row.phase); err != nil {
			t.Fatal(err)
		}
	}
	path := filepath.Join(dir, "device-boot", selection.MediaID, "media.raw")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("image"), 0600); err != nil {
		t.Fatal(err)
	}
	closeTestResource(t, db)
	store := MustNew(dir)
	t.Cleanup(func() { closeTestResource(t, store) })
	volumes, err := store.ListVolumes(t.Context())
	if err != nil || len(volumes) != 3 {
		t.Fatalf("migrated volumes=%+v error=%v", volumes, err)
	}
	deviceVolume, err := store.ResolveVolume(t.Context(), selection.MediaID)
	if err != nil || deviceVolume.OwnerDevice == nil || !reflect.DeepEqual(deviceVolume.BootSelection(), selection) || deviceVolume.Path != path || deviceVolume.Phase != domain.VolumeReady {
		t.Fatalf("migrated device media=%+v error=%v", deviceVolume, err)
	}
	bmcVolume, err := store.ResolveVolume(t.Context(), "bmc-image")
	if err != nil || bmcVolume.OwnerDevice != nil || bmcVolume.OwnerBMCMachineID != "bmc" || bmcVolume.OwnerTargetID != "bmc-target" {
		t.Fatalf("migrated BMC media=%+v error=%v", bmcVolume, err)
	}
	interrupted, err := store.ResolveVolume(t.Context(), "interrupted")
	if err != nil || interrupted.Phase != domain.VolumeCreating || interrupted.OwnerDevice == nil {
		t.Fatalf("lost interrupted reservation=%+v error=%v", interrupted, err)
	}
	machine, err := store.Resolve(t.Context(), "device-target")
	if err != nil || !reflect.DeepEqual(machine.BootIntent, intent) {
		t.Fatalf("lost boot intent=%+v error=%v", machine.BootIntent, err)
	}
	if bytes, err := os.ReadFile(path); err != nil || string(bytes) != "image" {
		t.Fatalf("migration moved or changed active backing file: %q %v", bytes, err)
	}
	db, err = store.database(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var legacyTables int
	if err := db.QueryRowContext(t.Context(), `SELECT count(*) FROM sqlite_master WHERE type='table' AND name='device_boot_media'`).Scan(&legacyTables); err != nil || legacyTables != 0 {
		t.Fatalf("legacy table remains=%d error=%v", legacyTables, err)
	}
	for _, statement := range []string{
		`UPDATE media_volumes SET bmc_machine_id='bmc' WHERE volume_id='device-image'`,
		`UPDATE media_volumes SET device_epoch=NULL WHERE volume_id='device-image'`,
		`UPDATE media_volumes SET target_machine_id='device-target' WHERE volume_id='interrupted'`,
		`UPDATE media_volumes SET bmc_machine_id='device-target' WHERE volume_id='bmc-image'`,
		`DELETE FROM virtual_devices WHERE id='board'`,
		`DELETE FROM machines WHERE id='interrupted-target'`,
	} {
		if _, err := db.ExecContext(t.Context(), statement); err == nil {
			t.Fatalf("ownership constraint accepted %s", statement)
		}
	}
}
