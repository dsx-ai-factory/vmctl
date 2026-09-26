// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package device

import (
	"maps"
	"regexp"
	"slices"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

// Descriptor is the interface a device's registered setup declares for each
// port. native.WriteDescriptor produces it; vmctl records it in the package.
type Descriptor struct {
	Filesystem bool                    `json:"filesystem,omitempty"`
	ABI        int                     `json:"abi"`
	Name       string                  `json:"name"`
	Ports      map[string]PCIInterface `json:"ports"`
}

// PortNames returns a stable order for provisioning and diagnostics.
func (d Descriptor) PortNames() []string { return slices.Sorted(maps.Keys(d.Ports)) }

var localName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)

// ValidName reports whether name is a valid device or port name.
func ValidName(name string) bool { return localName.MatchString(name) }

func invalid(summary string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: summary}
}

// ValidateDescriptor checks an ABI 2 descriptor with two or three valid ports.
func ValidateDescriptor(d Descriptor) error {
	if d.ABI != 2 || !ValidName(d.Name) || len(d.Ports) < 2 || len(d.Ports) > 3 {
		return invalid("device manifest requires ABI 2 and two or three named PCI ports")
	}
	for _, port := range d.PortNames() {
		if !ValidName(port) {
			return invalid("device manifest requires ABI 2 and two or three named PCI ports")
		}
		if err := ValidatePort(d.Ports[port]); err != nil {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device port interface is invalid", Fields: []diagnostic.Field{{Label: "port", Value: port}}, Cause: err}
		}
	}
	return nil
}

// ValidatePort accepts either a PCI function or a daemon-owned chip endpoint.
func ValidatePort(p PCIInterface) error {
	if !p.Chip {
		return ValidatePCIInterface(p)
	}
	if p.PCI != (PCIIdentity{}) || len(p.BARs) != 0 || p.DMA || p.NoINTx || p.MSIXVectors != 0 || p.DeferredReady || p.SRIOV != nil || p.PCIVendorBytes != 0 || p.PCIVPDBytes != 0 {
		return invalid("chip power port cannot declare a PCI interface")
	}
	return nil
}

// ValidatePCIInterface checks a PCI function's identity, BARs and capabilities.
func ValidatePCIInterface(p PCIInterface) error {
	if p.Chip {
		return invalid("chip power port has no PCI frontend")
	}
	if p.PCI.VendorID == 0 || p.PCI.DeviceID == 0 || len(p.BARs) == 0 || len(p.BARs) > 6 {
		return invalid("device PCI interface requires nonzero vendor/device IDs and one to six memory BARs")
	}
	if p.MSIXVectors > 64 || (p.MSIXVectors != 0 && (!p.NoINTx || len(p.BARs) > 5)) {
		return invalid("device MSI-X requires 1 to 64 vectors, no INTx and BAR5 reserved for its table")
	}
	if n := p.PCIVendorBytes; n != 0 && (n < 4 || n > 32 || n%4 != 0) {
		return invalid("device PCI vendor capability requires 4 to 32 bytes in whole dwords")
	}
	if n := p.PCIVPDBytes; n != 0 && (n < 4 || n > 32768 || n%4 != 0) {
		return invalid("device PCI VPD requires 4 bytes to 32 KiB in whole dwords")
	}
	if v := p.SRIOV; v != nil && (v.TotalVFs == 0 || v.TotalVFs > 255 || v.DeviceID == 0 || !p.DMA || p.MSIXVectors == 0) {
		return invalid("device SR-IOV requires 1 to 255 VFs, a VF device ID, DMA and MSI-X")
	}
	for _, size := range p.BARs {
		if size < 4096 || size > 1<<30 || size&(size-1) != 0 {
			return invalid("device memory BAR size must be a power of two from 4 KiB to 1 GiB")
		}
	}
	return nil
}
