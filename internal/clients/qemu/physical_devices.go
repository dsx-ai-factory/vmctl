// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package qemu

import (
	"fmt"
	"github.com/NVIDIA/vmctl/internal/pciplan"
	"github.com/NVIDIA/vmctl/internal/physicalpci"
)

type PhysicalDevice struct {
	Group          string
	HostPCIAddress string
	PCIAddress     string
}

func physicalIdentity(d PhysicalDevice) string { return "physical:" + d.HostPCIAddress }

func physicalDeviceArguments(request StartRequest) ([]string, error) {
	var args []string
	for i, d := range request.PhysicalDevices {
		if err := physicalpci.ValidateAddress(d.HostPCIAddress); err != nil {
			return nil, err
		}
		position, err := request.Hardware.Lookup(physicalIdentity(d))
		if err != nil {
			return nil, err
		}
		args = append(args, "-device", fmt.Sprintf("vfio-pci,id=vm-physical-device-%d,host=%s,bus=%s,addr=%s,multifunction=on", i, d.HostPCIAddress, pciplan.BusName(position.Address.Bus), position.Address.QEMU()))
	}
	return args, nil
}
