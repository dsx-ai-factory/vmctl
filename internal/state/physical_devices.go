// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package state

import (
	"context"
	"fmt"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/physicalpci"
)

func syncPhysicalDevices(ctx context.Context, r sqlRunner, machine domain.Machine) error {
	if _, err := r.ExecContext(ctx, "DELETE FROM machine_physical_devices WHERE machine_id = ?", machine.ID); err != nil {
		return fmt.Errorf("remove physical device reservations: %w", err)
	}
	for i, d := range machine.PhysicalDevices {
		if _, err := r.ExecContext(ctx, `INSERT INTO machine_physical_devices (machine_id, ordinal, name, source, host_pci_address, pci_address, restore_unbound, driver_override, restore_boot_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, machine.ID, i, d.Name, d.Source, d.HostPCIAddress, d.PCIAddress, boolInt(d.RestoreUnbound), d.DriverOverride, d.RestoreBootID); err != nil {
			return fmt.Errorf("reserve host PCI address %q for machine %q: %w", d.HostPCIAddress, machine.Name, err)
		}
	}
	return nil
}
func hydratePhysicalDevices(ctx context.Context, r sqlRunner, machine *domain.Machine) error {
	rows, err := r.QueryContext(ctx, `SELECT name, source, host_pci_address, pci_address, restore_unbound, driver_override, restore_boot_id FROM machine_physical_devices WHERE machine_id = ? ORDER BY ordinal`, machine.ID)
	if err != nil {
		return fmt.Errorf("load physical device reservations: %w", err)
	}
	for rows.Next() {
		var d domain.PhysicalDeviceAttachment
		if err := rows.Scan(&d.Name, &d.Source, &d.HostPCIAddress, &d.PCIAddress, &d.RestoreUnbound, &d.DriverOverride, &d.RestoreBootID); err != nil {
			return closeRows(fmt.Errorf("decode physical device reservation: %w", err), rows)
		}
		machine.PhysicalDevices = append(machine.PhysicalDevices, d)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close physical device reservations: %w", err)
	}
	return rows.Err()
}
func checkPhysicalDeviceConflicts(machine domain.Machine, machines []domain.Machine, excludeID string) error {
	seen := make(map[string]bool)
	for _, d := range machine.PhysicalDevices {
		if err := physicalpci.ValidateAddress(d.HostPCIAddress); err != nil {
			return err
		}
		conflict := func(owner domain.Machine) error {
			return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "host PCI address is already reserved", Fields: []diagnostic.Field{{Label: "host PCI address", Value: d.HostPCIAddress}, {Label: "requested machine", Value: machine.Name}, {Label: "existing machine", Value: owner.Name}, {Label: "existing machine ID", Value: owner.ID}, {Label: "existing stack", Value: owner.Stack}}, Hint: "remove the existing machine before assigning this PCI function again"}
		}
		if seen[d.HostPCIAddress] {
			return conflict(machine)
		}
		seen[d.HostPCIAddress] = true
		for _, other := range machines {
			if other.ID == excludeID {
				continue
			}
			for _, occupied := range other.PhysicalDevices {
				if occupied.HostPCIAddress == d.HostPCIAddress {
					return conflict(other)
				}
			}
		}
	}
	return nil
}
