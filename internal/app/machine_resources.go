// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"context"

	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/device"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/firmwarepackage"
	"github.com/nvidia-dev/vmctl/internal/lifecycle"
	"github.com/nvidia-dev/vmctl/internal/network"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

func newMachineResources(store *state.Store, disk lifecycle.MachineDisk, runtime backend.VM, networks network.Manager, config vmdconfig.VMDConfig, devices *device.Service, version device.QEMUVersionReader, firmware *firmwarepackage.Service, media lifecycle.MediaCleaner, emit EmitEvent) lifecycle.MachineService {
	deps := lifecycle.MachineDependencies{Store: store, Disk: disk, Backend: runtime, Network: networks, Config: config, Media: media}
	deps.BeforeStart = func(ctx context.Context, machine domain.Machine) error {
		if err := firmware.CheckMachine(ctx, machine); err != nil {
			return err
		}
		if version != nil {
			return deviceStartCheck(devices, version, emit)(ctx, machine)
		}
		return nil
	}
	return lifecycle.NewMachineServiceWithDependencies(deps)
}
