// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package lifecycle

import (
	"context"
	"reflect"

	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/physicalpci"
)

type physicalPCIHost interface {
	Plan([]domain.PhysicalDeviceAttachment) ([]domain.PhysicalDeviceAttachment, error)
	Bind([]domain.PhysicalDeviceAttachment) error
	Release([]domain.PhysicalDeviceAttachment) error
}

func pciHost(host physicalPCIHost) physicalPCIHost {
	if host != nil {
		return host
	}
	return physicalpci.Host{}
}

func (s transitionService) preparePhysicalDevices(ctx context.Context, machine domain.Machine) (domain.Machine, error) {
	if len(machine.PhysicalDevices) == 0 {
		return machine, nil
	}
	if machine.Runtime == nil {
		return machine, &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "physical PCI devices require durable runtime preparation"}
	}
	host := pciHost(s.PCI)
	planned, err := host.Plan(machine.PhysicalDevices)
	if err != nil {
		return machine, err
	}
	updated, err := s.Store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if !reflect.DeepEqual(current.PhysicalDevices, machine.PhysicalDevices) || !reflect.DeepEqual(current.Runtime, machine.Runtime) {
			return stateRace("prepare physical PCI devices", current, "the selected device reservations and runtime")
		}
		current.PhysicalDevices = planned
		return nil
	})
	if err != nil {
		return machine, err
	}
	return updated, host.Bind(updated.PhysicalDevices)
}

type physicalDeviceStore interface {
	Update(context.Context, string, func(*domain.Machine) error) (domain.Machine, error)
}

// Called under the machine operation claim, after proving the process absent.
func releasePhysicalDevices(ctx context.Context, store physicalDeviceStore, machine domain.Machine, host physicalPCIHost) error {
	needsRestore := false
	for _, d := range machine.PhysicalDevices {
		needsRestore = needsRestore || d.RestoreUnbound
	}
	if !needsRestore {
		return nil
	}
	if err := pciHost(host).Release(machine.PhysicalDevices); err != nil {
		return err
	}
	_, err := store.Update(ctx, machine.ID, func(current *domain.Machine) error {
		if !reflect.DeepEqual(current.PhysicalDevices, machine.PhysicalDevices) {
			return stateRace("release physical PCI devices", current, "the selected device reservations")
		}
		for i := range current.PhysicalDevices {
			current.PhysicalDevices[i].RestoreUnbound = false
			current.PhysicalDevices[i].DriverOverride = ""
			current.PhysicalDevices[i].RestoreBootID = ""
		}
		return nil
	})
	return err
}
