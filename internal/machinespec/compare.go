// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package machinespec

import (
	"maps"
	"reflect"
	"slices"

	"github.com/nvidia-dev/vmctl/internal/domain"
)

// FirstMachineDifference reports the first canonical desired field that does
// not match its durable machine registration. Runtime and observation fields
// are intentionally excluded.
func FirstMachineDifference(spec ResolvedMachineSpec, machine domain.Machine) (Field, bool) {
	if spec.ID != machine.ID || spec.Name != machine.Name || spec.VsockCID != machine.VsockCID {
		return FieldIdentity, true
	}
	if spec.Stack != machine.Stack {
		return FieldStack, true
	}
	if spec.Image.Tag != machine.Image || spec.Image.ID != machine.BackingImageID || spec.Image.Hash != machine.BackingImageHash {
		return FieldImage, true
	}
	if spec.Arch != machine.Arch {
		return FieldArch, true
	}
	if spec.MachineType != machine.MachineType {
		return FieldMachineType, true
	}
	if spec.CPUModel != machine.CPUModel {
		return FieldCPUModel, true
	}
	if spec.SMBIOSManufacturer != machine.SMBIOSManufacturer {
		return FieldSMBIOSManufacturer, true
	}
	if spec.SMBIOSProduct != machine.SMBIOSProduct {
		return FieldSMBIOSProduct, true
	}
	if spec.SMBIOSSerial != machine.SMBIOSSerial {
		return FieldSMBIOSSerial, true
	}
	if spec.CPUs != machine.CPUs {
		return FieldCPUs, true
	}
	if spec.MemoryMiB != machine.MemoryMiB {
		return FieldMemory, true
	}
	if spec.MaxNICSlots != machine.MaxNICSlots {
		return FieldMaxNICSlots, true
	}
	if spec.NICModel != machine.NICModel {
		return FieldNICModel, true
	}
	if spec.Firmware != machine.Firmware {
		return FieldFirmware, true
	}
	if !slices.Equal(spec.NICs, machine.NICs) {
		return FieldNICs, true
	}
	if spec.AllowEgress != machine.AllowEgress {
		return FieldAllowEgress, true
	}
	if !slices.Equal(spec.Publications, machine.Publications) {
		return FieldPublications, true
	}
	if !maps.Equal(spec.Environment, machine.Env) {
		return FieldEnvironment, true
	}
	if spec.BootOnceNetwork != machine.BootOnceNetwork {
		return FieldBootOnceNetwork, true
	}
	if spec.SSHUser != machine.SSHUser {
		return FieldSSHUser, true
	}
	if !reflect.DeepEqual(spec.ImageProbes, machine.ImageProbes) ||
		!reflect.DeepEqual(spec.ProbeOverride, machine.ProbeOverride) ||
		!reflect.DeepEqual(spec.Probes, machine.Probes) {
		return FieldProbes, true
	}
	return "", false
}
