// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package state

import (
	"errors"
	"reflect"
	"sync"
	"testing"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
)

func pciMachine(id, address string) domain.Machine {
	return domain.Machine{ID: id, Name: id, Stack: "stack-" + id, State: domain.MachineStopped, PhysicalDevices: []domain.PhysicalDeviceAttachment{{Name: "gpu", Source: "gpu", HostPCIAddress: address, PCIAddress: "0000:01:00.0"}}}
}
func TestPhysicalReservationsPersistAndReleaseOnRemoval(t *testing.T) {
	dir := t.TempDir()
	store := MustNew(dir)
	first := pciMachine("first", "0000:41:00.0")
	first.PhysicalDevices[0].RestoreUnbound = true
	first.PhysicalDevices[0].DriverOverride = "original"
	first.PhysicalDevices[0].RestoreBootID = "host-boot"
	if err := store.Add(t.Context(), first); err != nil {
		t.Fatal(err)
	}
	closeTestResource(t, store)
	store = MustNew(dir)
	t.Cleanup(func() { closeTestResource(t, store) })
	got, err := store.Resolve(t.Context(), first.ID)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got.PhysicalDevices, first.PhysicalDevices) {
		t.Fatalf("reservation lost: %+v", got.PhysicalDevices)
	}
	if _, err := store.Remove(t.Context(), first.ID); err == nil {
		t.Fatal("removed pending binding restore record")
	}
	second := pciMachine("second", first.PhysicalDevices[0].HostPCIAddress)
	err = store.Add(t.Context(), second)
	want := "host PCI address is already reserved\n  host PCI address: 0000:41:00.0\n  requested machine: second\n  existing machine: first\n  existing machine ID: first\n  existing stack: stack-first\n  hint: remove the existing machine before assigning this PCI function again"
	var diagnosticError *diagnostic.Error
	if err == nil || !errors.As(err, &diagnosticError) || diagnosticError.Error() != want {
		t.Fatalf("got %v; want %s", err, want)
	}
	if _, err := store.Update(t.Context(), first.ID, func(m *domain.Machine) error {
		m.PhysicalDevices[0].RestoreUnbound = false
		m.PhysicalDevices[0].DriverOverride = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Remove(t.Context(), first.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.Add(t.Context(), second); err != nil {
		t.Fatal(err)
	}
}
func TestPhysicalReservationsAreAtomicAcrossStoreConnections(t *testing.T) {
	dir := t.TempDir()
	stores := []*Store{MustNew(dir), MustNew(dir)}
	for _, s := range stores {
		t.Cleanup(func() { closeTestResource(t, s) })
	}
	start := make(chan struct{})
	results := make(chan error, 2)
	var wg sync.WaitGroup
	for i, id := range []string{"one", "two"} {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			results <- stores[i].Add(t.Context(), pciMachine(id, "0000:41:00.0"))
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	successes, conflicts := 0, 0
	for err := range results {
		if err == nil {
			successes++
			continue
		}
		var d *diagnostic.Error
		if !errors.As(err, &d) || d.Code != diagnostic.CodeConflict {
			t.Fatalf("unexpected reservation failure: %v", err)
		}
		conflicts++
	}
	if successes != 1 || conflicts != 1 {
		t.Fatalf("successes=%d conflicts=%d", successes, conflicts)
	}
}
func TestPhysicalReservationUpdateIsAtomic(t *testing.T) {
	store := MustNew(t.TempDir())
	t.Cleanup(func() { closeTestResource(t, store) })
	for _, m := range []domain.Machine{pciMachine("one", "0000:41:00.0"), pciMachine("two", "0000:61:00.0")} {
		if err := store.Add(t.Context(), m); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.Update(t.Context(), "two", func(m *domain.Machine) error { m.PhysicalDevices[0].HostPCIAddress = "0000:41:00.0"; return nil }); err == nil {
		t.Fatal("update stole a reservation")
	}
	got, err := store.Resolve(t.Context(), "two")
	if err != nil {
		t.Fatal(err)
	}
	if got.PhysicalDevices[0].HostPCIAddress != "0000:61:00.0" {
		t.Fatal("failed update changed reservation")
	}
	if err := store.ValidateMachineClone(got); err == nil {
		t.Fatal("cloned exclusive device")
	}
	duplicate := pciMachine("duplicate", "0000:71:00.0")
	duplicate.PhysicalDevices = append(duplicate.PhysicalDevices, duplicate.PhysicalDevices[0])
	if err := store.Add(t.Context(), duplicate); err == nil {
		t.Fatal("accepted duplicate function in one machine")
	}
}

func TestPhysicalMigrationPreservesExistingMachine(t *testing.T) {
	dir := t.TempDir()
	db := openStoreAtMigrationVersion(t, dir, 65)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO machines (id,name,image,backing_image_id,backing_image_hash,disk_path,arch,machine_type,cpu_model,smbios_manufacturer,smbios_product,smbios_serial,nic_model,firmware,cpus,memory_mib,allow_egress,boot_once_network,vsock_cid,ssh_user,state,created_at,stack,config_drive_path) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		"node", "node", "", nil, "", "", "x86_64", "", "", "", "", "", "", "", 2, 512, 0, 0, 42, "vm", "stopped", "2026-11-09T00:00:00Z", "", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO machine_tpm (machine_id) VALUES (?)`, "node"); err != nil {
		t.Fatal(err)
	}
	closeTestResource(t, db)
	store := MustNew(dir)
	t.Cleanup(func() { closeTestResource(t, store) })
	m, err := store.Resolve(t.Context(), "node")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.PhysicalDevices) != 0 || m.State != domain.MachineStopped || m.CPUs != 2 || !m.TPM {
		t.Fatalf("migration changed existing machine: %+v", m)
	}
}

func TestPhysicalFunctionBundleReservationRollback(t *testing.T) {
	store := MustNew(t.TempDir())
	t.Cleanup(func() { closeTestResource(t, store) })
	owner := pciMachine("owner", "0000:41:00.1")
	if err := store.Add(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	bundle := pciMachine("bundle", "0000:41:00.0")
	bundle.PhysicalDevices[0].Name = "gpu/graphics"
	bundle.PhysicalDevices = append(bundle.PhysicalDevices, domain.PhysicalDeviceAttachment{Name: "gpu/audio", Source: "gpu", HostPCIAddress: "0000:41:00.1"})
	if err := store.Add(t.Context(), bundle); err == nil {
		t.Fatal("stole occupied audio function")
	}
	// A conflict on the second function must not leave the first reserved.
	if err := store.Add(t.Context(), pciMachine("probe", "0000:41:00.0")); err != nil {
		t.Fatalf("failed bundle left a reservation: %v", err)
	}
}

func TestPhysicalRestoreBootMigrationPreservesPendingRecord(t *testing.T) {
	dir := t.TempDir()
	db := openStoreAtMigrationVersion(t, dir, 68)
	if _, err := db.ExecContext(t.Context(), `INSERT INTO machines (id,name,image,disk_path,arch,machine_type,cpu_model,nic_model,firmware,cpus,memory_mib,allow_egress,boot_once_network,vsock_cid,ssh_user,state,created_at,stack) VALUES ('node','node','','','x86_64','','','','',2,1024,0,0,0,'','stopped','2026-11-09T00:00:00Z','')`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.ExecContext(t.Context(), `INSERT INTO machine_physical_devices (machine_id,ordinal,name,source,host_pci_address,pci_address,restore_unbound,driver_override) VALUES ('node',0,'gpu','gpu','0000:41:00.0','0000:01:00.0',1,'original')`); err != nil {
		t.Fatal(err)
	}
	closeTestResource(t, db)
	store := MustNew(dir)
	defer closeTestResource(t, store)
	m, err := store.Resolve(t.Context(), "node")
	if err != nil {
		t.Fatal(err)
	}
	if len(m.PhysicalDevices) != 1 || !m.PhysicalDevices[0].RestoreUnbound || m.PhysicalDevices[0].DriverOverride != "original" || m.PhysicalDevices[0].RestoreBootID != "" {
		t.Fatalf("changed historical restore evidence: %+v", m.PhysicalDevices)
	}
}
