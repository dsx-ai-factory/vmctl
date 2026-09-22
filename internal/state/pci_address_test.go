// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package state

import (
	"github.com/nvidia-dev/vmctl/internal/domain"
	"testing"
)

func TestDevicePCIAddressSurvivesReload(t *testing.T) {
	s := MustNew(t.TempDir())
	t.Cleanup(func() {
		if err := s.Close(); err != nil {
			t.Error(err)
		}
	})
	d := teardownDevice(t, s)
	m := domain.Machine{ID: "machine", Name: "machine", Stack: "lab", State: domain.MachineStopped,
		Devices: []domain.DeviceAttachment{{Name: "nic", DeviceID: d.ID, Source: d.Name, Port: "left", Library: d.Library, PCIAddress: "0000:03:00.0"}}}
	if err := s.Add(t.Context(), m); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	got, err := s.Resolve(t.Context(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Devices) != 1 || got.Devices[0].PCIAddress != "0000:03:00.0" {
		t.Fatalf("lost placement: %+v", got.Devices)
	}
	if _, err := s.Update(t.Context(), m.ID, func(current *domain.Machine) error { current.Devices[0].PCIAddress = ""; return nil }); err != nil {
		t.Fatal(err)
	}
	got, err = s.Resolve(t.Context(), m.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Devices[0].PCIAddress != "" {
		t.Fatal("automatic placement not restored")
	}
}

func TestPCIAddressMigrationPreservesAutomaticBindings(t *testing.T) {
	dir := t.TempDir()
	db := openStoreAtMigrationVersion(t, dir, 43)
	if err := insertMachine(t.Context(), db, domain.Machine{ID: "machine", Name: "machine", Stack: "lab", State: domain.MachineStopped}); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO virtual_devices(id,name,stack,build,library,descriptor) VALUES('device','lab/device','lab','','/device.so','{"abi":2,"name":"simple","ports":{}}')`,
		`INSERT INTO virtual_device_ports(device_id,port,binding_id,policy) VALUES('device','left','binding','{}')`,
		`INSERT INTO machine_device_bindings(machine_id,name,device_id,port) VALUES('machine','nic','device','left')`,
	} {
		if _, err := db.ExecContext(t.Context(), statement); err != nil {
			t.Fatal(err)
		}
	}
	closeTestResource(t, db)
	s := MustNew(dir)
	t.Cleanup(func() { closeTestResource(t, s) })
	got, err := s.Resolve(t.Context(), "machine")
	if err != nil {
		t.Fatal(err)
	}
	if len(got.Devices) != 1 || got.Devices[0].PCIAddress != "" || got.Devices[0].Port != "left" {
		t.Fatalf("migration changed binding: %+v", got.Devices)
	}
}
