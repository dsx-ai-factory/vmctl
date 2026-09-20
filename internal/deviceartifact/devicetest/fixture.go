// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package devicetest supplies in-memory, non-executable ELF fixtures for package tests.
package devicetest

import (
	"encoding/binary"

	"github.com/nvidia-dev/vmctl/internal/deviceartifact"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

func Bundle(architecture string) (deviceartifact.Bundle, error) {
	library := make([]byte, 64)
	copy(library, []byte{0x7f, 'E', 'L', 'F', 2, 1, 1})
	binary.LittleEndian.PutUint16(library[16:], 3)
	machine, variant := uint16(62), "v1"
	if architecture == "arm64" {
		machine, variant = 183, "v8"
	}
	binary.LittleEndian.PutUint16(library[18:], machine)
	binary.LittleEndian.PutUint32(library[20:], 1)
	binary.LittleEndian.PutUint16(library[52:], 64)
	metadata := deviceartifact.Metadata{
		Schema: deviceartifact.Schema, Name: "simple", Version: "1.0.0",
		Platform:           deviceartifact.Platform{OS: "linux", Architecture: architecture, Variant: variant},
		Runtime:            deviceartifact.Runtime{NativeABI: 2, Frontend: "vmctl-pci-v2", QEMU: []string{"9.2.4"}},
		Libc:               deviceartifact.Libc{Name: "glibc", MinimumVersion: "2.35"},
		GuestArchitectures: []string{"x86_64"}, GuestMachines: []string{"q35"},
		Device:  domain.DeviceDescriptor{ABI: 2, Name: "simple", Ports: Ports("left", "right")},
		Library: deviceartifact.Library{Digest: deviceartifact.Digest(library), Size: int64(len(library))},
	}
	config, err := deviceartifact.Encode(metadata)
	return deviceartifact.Bundle{Metadata: metadata, Library: library, Config: config}, err
}

// Ports supplies a fresh one-BAR interface for each named fixture port.
func Ports(names ...string) map[string]device.PCIInterface {
	ports := make(map[string]device.PCIInterface, len(names))
	for _, name := range names {
		ports[name] = device.PCIInterface{PCI: device.PCIIdentity{VendorID: 4660, DeviceID: 4592, ClassID: 0x0880, Revision: 0xff}, BARs: []uint64{4096}}
	}
	return ports
}
