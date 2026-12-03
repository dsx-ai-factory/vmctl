// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package qemu

import (
	"github.com/NVIDIA/vmctl/internal/backend"
	"github.com/NVIDIA/vmctl/internal/domain"
	"testing"
)

func TestPhysicalAttachmentsUseVFIOWithoutEmulatedConfiguration(t *testing.T) {
	m := domain.Machine{PhysicalDevices: []domain.PhysicalDeviceAttachment{{HostPCIAddress: "0000:41:00.0", PCIAddress: "0000:02:00.0"}}}
	request := startRequest(m, domain.NetworkAttachment{}, backend.StartOptions{})
	if len(request.Devices) != 0 || len(request.PhysicalDevices) != 1 || request.PhysicalDevices[0].HostPCIAddress != "0000:41:00.0" || request.PhysicalDevices[0].PCIAddress != "0000:02:00.0" {
		t.Fatalf("invalid physical launch request: %+v", request)
	}
}

func TestPhysicalFunctionBundlePreservesPlacementGroup(t *testing.T) {
	m := domain.Machine{PhysicalDevices: []domain.PhysicalDeviceAttachment{{Name: "gpu/graphics", HostPCIAddress: "0000:41:00.0"}, {Name: "gpu/audio", HostPCIAddress: "0000:41:00.1"}, {Name: "single", HostPCIAddress: "0000:61:00.0"}}}
	request := startRequest(m, domain.NetworkAttachment{}, backend.StartOptions{})
	if len(request.PhysicalDevices) != 3 || request.PhysicalDevices[0].Group != "physical:gpu" || request.PhysicalDevices[1].Group != "physical:gpu" || request.PhysicalDevices[2].Group != "" {
		t.Fatalf("lost grouping: %+v", request.PhysicalDevices)
	}
}
