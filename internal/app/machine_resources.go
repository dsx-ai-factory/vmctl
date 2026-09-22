// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"github.com/nvidia-dev/vmctl/internal/backend"
	"github.com/nvidia-dev/vmctl/internal/device"
	"github.com/nvidia-dev/vmctl/internal/lifecycle"
	"github.com/nvidia-dev/vmctl/internal/network"
	"github.com/nvidia-dev/vmctl/internal/state"
	"github.com/nvidia-dev/vmctl/internal/vmdconfig"
)

func newMachineResources(store *state.Store, disk lifecycle.MachineDisk, runtime backend.VM, networks network.Manager, config vmdconfig.VMDConfig, devices *device.Service, version device.QEMUVersionReader, media lifecycle.MediaCleaner, emit EmitEvent) lifecycle.MachineService {
	deps := lifecycle.MachineDependencies{Store: store, Disk: disk, Backend: runtime, Network: networks, Config: config, Media: media}
	if version != nil {
		deps.BeforeStart = deviceStartCheck(devices, version, emit)
	}
	return lifecycle.NewMachineServiceWithDependencies(deps)
}
