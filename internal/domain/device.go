// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package domain

import (
	"maps"
	"slices"

	"github.com/nvidia-dev/vmctl/internal/devicecore/transport"
	"github.com/nvidia-dev/vmctl/pkg/device"
)

// MaximumNativeDeviceAttachments bounds the supported native PCI placement
// window, slots 0x12 through 0x1e. Direct NICs can reduce the available capacity.
const MaximumNativeDeviceAttachments = 13

type DeviceDescriptor struct {
	Filesystem bool                           `json:"filesystem,omitempty"`
	ABI        int                            `json:"abi"`
	Name       string                         `json:"name"`
	Ports      map[string]device.PCIInterface `json:"ports"`
}

// PortNames returns a stable order for provisioning and diagnostics.
func (d DeviceDescriptor) PortNames() []string { return slices.Sorted(maps.Keys(d.Ports)) }

type VirtualDevice struct {
	LifecycleEpoch string           `json:"-"`
	Phase          string           `json:"phase"`
	ID             string           `json:"id"`
	Name           string           `json:"name"`
	Stack          string           `json:"stack"`
	Build          string           `json:"build"`
	Image          string           `json:"image,omitempty"`
	ImageDigest    string           `json:"image_digest,omitempty"`
	Library        string           `json:"library"`
	Descriptor     DeviceDescriptor `json:"descriptor"`
	Ports          []DevicePort     `json:"ports"`
	// SharedMemoryBytes and SharedMemoryDisabled are stack-attachment
	// choices, not part of the device package's own declaration: unlike
	// Descriptor, neither is checked for equality against an existing
	// image's metadata. Zero SharedMemoryBytes means vmctl's own default
	// (SharedMemorySegmentSize).
	SharedMemoryBytes    int  `json:"shared_memory_bytes,omitempty"`
	SharedMemoryDisabled bool `json:"shared_memory_disabled,omitempty"`
}

// ResolvedSharedMemoryBytes is the size preparePorts and HydrateLocalPeers
// both use: the stack's own declared override, or vmctl's generic default
// when the stack did not choose one. It is meaningless when
// SharedMemoryDisabled is set - callers must check that first.
func (d VirtualDevice) ResolvedSharedMemoryBytes() int {
	if d.SharedMemoryBytes != 0 {
		return d.SharedMemoryBytes
	}
	return SharedMemorySegmentSize
}

type DevicePort struct {
	Lifecycle []string               `json:"lifecycle,omitempty"`
	Name      string                 `json:"name"`
	BindingID string                 `json:"binding_id"`
	PeerID    string                 `json:"peer_id"`
	PeerIDs   []string               `json:"peer_ids,omitempty"`
	Network   string                 `json:"network"`
	Address   string                 `json:"address"`
	Server    bool                   `json:"server"`
	MachineID string                 `json:"machine_id,omitempty"`
	Policy    transport.Config       `json:"-"`
	Peers     []transport.PeerConfig `json:"-"`
	Offer     string                 `json:"-"`
}

type DeviceAttachment struct {
	PCIAddress string                 `json:"pci_address,omitempty"`
	Lifecycle  []string               `json:"lifecycle,omitempty"`
	Name       string                 `json:"name"`
	DeviceID   string                 `json:"device_id"`
	Source     string                 `json:"source"`
	Port       string                 `json:"port"`
	Library    string                 `json:"library"`
	Descriptor DeviceDescriptor       `json:"descriptor"`
	Policy     transport.Config       `json:"-"`
	Peers      []transport.PeerConfig `json:"-"`
}

// DeviceImageUpdate stages a verified package replacement against an exact
// catalog snapshot. Bindings and the device descriptor must remain unchanged.
type DeviceImageUpdate struct {
	Expected VirtualDevice
	Desired  VirtualDevice
}
