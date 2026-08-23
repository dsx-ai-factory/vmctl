// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package cli

import (
	"maps"
	"time"

	"github.com/awrenn/vm/internal/domain"
	"github.com/awrenn/vm/internal/machinespec"
)

func machineFromResolvedSpec(spec machinespec.ResolvedMachineSpec, createdAt time.Time) domain.Machine {
	return domain.Machine{
		ID: spec.ID, Name: spec.Name, Stack: spec.Stack,
		Image: spec.Image.Tag, BackingImageID: spec.Image.ID, BackingImageHash: spec.Image.Hash,
		Arch: spec.Arch, MachineType: spec.MachineType, CPUModel: spec.CPUModel,
		SMBIOSManufacturer: spec.SMBIOSManufacturer, SMBIOSProduct: spec.SMBIOSProduct, SMBIOSSerial: spec.SMBIOSSerial, CPUs: spec.CPUs, MemoryMiB: spec.MemoryMiB, MaxNICSlots: spec.MaxNICSlots, NICModel: spec.NICModel, Firmware: spec.Firmware,
		NICs:        append([]domain.MachineNIC(nil), spec.NICs...),
		AllowEgress: spec.AllowEgress, Publications: append([]domain.PortPublication(nil), spec.Publications...),
		Env: maps.Clone(spec.Environment), BootOnceNetwork: spec.BootOnceNetwork,
		VsockCID: spec.VsockCID, SSHUser: spec.SSHUser,
		ImageProbes: spec.ImageProbes, ProbeOverride: spec.ProbeOverride, Probes: spec.Probes,
		State: domain.MachineStopped, CreatedAt: createdAt,
	}
}
