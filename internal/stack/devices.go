// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package stack

import (
	"context"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/device"
	"github.com/nvidia-dev/vmctl/internal/diagnostic"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"github.com/nvidia-dev/vmctl/internal/ociregistry"
	"gopkg.in/yaml.v3"
)

type DeviceConfig struct {
	Build string `yaml:"build,omitempty"`
	Image string `yaml:"image,omitempty"`
	// SharedMemoryBytes overrides vmctl's default shared-memory segment
	// size for this device's peer transport. Zero (the default) means
	// vmctl's own generic default (domain.SharedMemorySegmentSize); devices
	// never see or choose this, only the stack author does.
	SharedMemoryBytes int `yaml:"shared_memory_bytes,omitempty"`
	// DisableSharedMemory turns off the shared-memory data path entirely for
	// this device's peer transport, falling back to the unix socket alone.
	// Same-host peers negotiate shared memory transparently and already
	// fall back to the socket on any failure; this is for deployments that
	// want that never attempted at all, not a correctness switch.
	DisableSharedMemory bool `yaml:"disable_shared_memory,omitempty"`
}

// minSharedMemoryBytes and maxSharedMemoryBytes bound a stack-declared
// shared-memory override. The minimum keeps every ring's data region
// comfortably above sharedmem.ringHeaderSize once split in half for duplex
// traffic; the maximum keeps a mistyped value from allocating an
// unreasonable amount of host memory per device pair.
const (
	minSharedMemoryBytes = 4096
	maxSharedMemoryBytes = 64 << 20
)

type VMDeviceConfig struct {
	PCIAddress string   `yaml:"pci_address,omitempty"`
	Lifecycle  []string `yaml:"lifecycle,omitempty"`
	Source     string   `yaml:"source"`
	Port       string   `yaml:"port"`
}

func (c Config) validateDevices() error {
	if len(c.Devices) != 0 && c.Version != FormatVersionV5 {
		return fmt.Errorf("devices require stack format 0.5")
	}
	descriptors := make(map[string]domain.DeviceDescriptor)
	for _, name := range SortedKeys(c.Devices) {
		configured := c.Devices[name]
		if !device.ValidName(name) {
			return fmt.Errorf("device %q requires a valid local name", name)
		}
		if (configured.Build == "") == (configured.Image == "") || (strings.TrimSpace(configured.Build) == "" && strings.TrimSpace(configured.Image) == "") {
			return fmt.Errorf("device %q requires exactly one of build or image", name)
		}
		if bytes := configured.SharedMemoryBytes; bytes != 0 && (bytes < minSharedMemoryBytes || bytes > maxSharedMemoryBytes || bytes%4096 != 0) {
			return fmt.Errorf("device %q shared_memory_bytes must be a multiple of 4096 from %d to %d", name, minSharedMemoryBytes, maxSharedMemoryBytes)
		}
		if configured.DisableSharedMemory && configured.SharedMemoryBytes != 0 {
			return fmt.Errorf("device %q cannot set both disable_shared_memory and shared_memory_bytes", name)
		}
		if configured.Image != "" {
			if _, err := ociregistry.ParseReference(configured.Image, false); err != nil {
				return fmt.Errorf("device %q image: %w", name, err)
			}
			continue
		}
		descriptor, err := device.LoadDescriptor(configured.Build)
		if err != nil {
			return fmt.Errorf("device %q: %w", name, err)
		}
		descriptors[name] = descriptor
	}
	owners := make(map[string]string)
	for _, name := range SortedKeys(c.VMs) {
		vm := c.VMs[name]
		if len(vm.Devices) != 0 && c.Version != FormatVersionV5 {
			return fmt.Errorf("VM %q devices require stack format 0.5", name)
		}
		pciCount := 0
		for _, attachment := range vm.Devices {
			// Image interfaces are checked after package resolution during planning.
			if descriptor, known := descriptors[attachment.Source]; known && !descriptor.Ports[attachment.Port].Chip {
				pciCount++
			}
		}
		if pciCount > domain.MaximumNativeDeviceAttachments {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "VM has too many native device attachments",
				Fields: []diagnostic.Field{{Label: "VM", Value: name}, {Label: "attachments", Value: fmt.Sprint(pciCount)}, {Label: "maximum", Value: fmt.Sprint(domain.MaximumNativeDeviceAttachments)}},
				Hint:   "split device attachments across VMs"}
		}
		var addresses []string
		for _, binding := range SortedKeys(vm.Devices) {
			if address := vm.Devices[binding].PCIAddress; address != "" {
				addresses = append(addresses, address)
			}
		}
		if _, err := domain.NativePCIBuses(addresses); err != nil {
			return fmt.Errorf("VM %q: %w", name, err)
		}
		for _, binding := range SortedKeys(vm.Devices) {
			attachment := vm.Devices[binding]
			seenGrants := make(map[string]bool)
			for _, grant := range attachment.Lifecycle {
				if (grant != "observe" && grant != "ensure_on") || seenGrants[grant] {
					return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device lifecycle grants must be unique observe or ensure_on values", Fields: []diagnostic.Field{{Label: "VM", Value: name}, {Label: "attachment", Value: binding}}}
				}
				seenGrants[grant] = true
			}
			if !device.ValidName(binding) {
				return fmt.Errorf("VM %q device binding %q is invalid", name, binding)
			}
			if _, ok := c.Devices[attachment.Source]; !ok {
				return fmt.Errorf("VM %q references unknown device %q", name, attachment.Source)
			}
			d, local := descriptors[attachment.Source]
			_, declared := d.Ports[attachment.Port]
			if !device.ValidName(attachment.Port) || (local && !declared) {
				return fmt.Errorf("VM %q device %q references unknown port %q", name, attachment.Source, attachment.Port)
			}
			if local && d.Ports[attachment.Port].Chip && attachment.PCIAddress != "" {
				return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "power-only device port cannot have a PCI address",
					Fields: []diagnostic.Field{{Label: "VM", Value: name}, {Label: "attachment", Value: binding}},
					Hint:   "omit pci_address from the power-only attachment"}
			}
			key := attachment.Source + ":" + attachment.Port
			if owner, ok := owners[key]; ok {
				return fmt.Errorf("VM %q and VM %q both bind device port %q", owner, name, key)
			}
			owners[key] = name
		}
	}
	return nil
}

// Reject even empty declarations in old formats: merely recognizing the new
// field would otherwise change their formerly strict schemas.
func validateDeviceFieldVersions(document *yaml.Node, version string) error {
	if version == FormatVersionV5 || document.Kind != yaml.DocumentNode || len(document.Content) == 0 {
		return nil
	}
	root := document.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(root.Content); i += 2 {
		key, value := root.Content[i], root.Content[i+1]
		if key.Value == "devices" {
			return fmt.Errorf("line %d: devices require stack format 0.5", key.Line)
		}
		if key.Value != "vms" || value.Kind != yaml.MappingNode {
			continue
		}
		for j := 1; j < len(value.Content); j += 2 {
			vm := value.Content[j]
			if vm.Kind != yaml.MappingNode {
				continue
			}
			for k := 0; k+1 < len(vm.Content); k += 2 {
				if vm.Content[k].Value == "devices" {
					return fmt.Errorf("line %d: VM devices require stack format 0.5", vm.Content[k].Line)
				}
			}
		}
	}
	return nil
}

// Resource identifies a declaration or VM in the stack's dependency DAG. Native
// devices are realized inside their owning VMs; the device vertex prepares the
// artifact and authorized bindings, and does not start a separate process.
type Resource struct{ Kind, Name string }

func (c Config) ResourceOrder() ([]Resource, error) {
	order, err := c.VMOrder()
	if err != nil {
		return nil, err
	}
	result := make([]Resource, 0, len(c.Devices)+len(order))
	for _, name := range SortedKeys(c.Devices) {
		result = append(result, Resource{Kind: "device", Name: name})
	}
	for _, name := range order {
		result = append(result, Resource{Kind: "vm", Name: name})
	}
	return result, nil
}

func sameDeviceAttachments(left, right []domain.DeviceAttachment) bool {
	if len(left) != len(right) {
		return false
	}
	for i, a := range left {
		b := right[i]
		if a.Name != b.Name || a.DeviceID != b.DeviceID || a.Port != b.Port || a.PCIAddress != b.PCIAddress || a.Library != b.Library || a.Source != b.Source || !reflect.DeepEqual(a.Descriptor, b.Descriptor) || !sameLifecycleGrants(a.Lifecycle, b.Lifecycle) {
			return false
		}
	}
	return true
}

// planDeviceUpdates rejects stale snapshots and omitted consumers before any
// restart. In particular, an orphan must not silently keep the old package.
func (s StackService) planDeviceUpdates(ctx context.Context, config Config, targets UpTargets, request UpRequest) (map[string]bool, error) {
	affected := make(map[string]bool)
	if len(request.DeviceUpdates) == 0 {
		return affected, nil
	}
	if err := s.Store.ValidateDeviceImageUpdates(ctx, config.Name, request.DeviceUpdates); err != nil {
		return nil, err
	}
	byID := make(map[string]string)
	for name, target := range targets.machines {
		byID[target.ID] = name
	}
	for _, update := range request.DeviceUpdates {
		for _, port := range update.Expected.Ports {
			if port.MachineID == "" {
				continue
			}
			name, ok := byID[port.MachineID]
			if !ok {
				return nil, &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "device image update has an undeclared attached machine",
					Fields: []diagnostic.Field{{Label: "device", Value: update.Expected.Name}, {Label: "machine ID", Value: port.MachineID}},
					Hint:   "restore the attached machine to the stack file or remove it before updating the device"}
			}
			if update.Expected.ImageDigest != update.Desired.ImageDigest || update.Expected.Library != update.Desired.Library {
				affected[name] = true
			}
		}
	}
	return affected, nil
}

func updatedDeviceAttachments(saved []domain.DeviceAttachment, updates []domain.DeviceImageUpdate) []domain.DeviceAttachment {
	result := append([]domain.DeviceAttachment(nil), saved...)
	for i := range result {
		for _, update := range updates {
			if result[i].DeviceID == update.Expected.ID {
				result[i].Library = update.Desired.Library
				result[i].Descriptor = update.Desired.Descriptor
			}
		}
	}
	return result
}

func sameLifecycleGrants(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}
