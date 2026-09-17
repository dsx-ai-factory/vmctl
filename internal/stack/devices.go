// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package stack

import (
	"fmt"
	"slices"
	"strings"

	"github.com/nvidia-dev/vmctl/internal/device"
	"github.com/nvidia-dev/vmctl/internal/domain"
	"gopkg.in/yaml.v3"
)

type DeviceConfig struct {
	Build string `yaml:"build"`
}
type VMDeviceConfig struct {
	Source string `yaml:"source"`
	Port   string `yaml:"port"`
}

func (c Config) validateDevices() error {
	if len(c.Devices) != 0 && c.Version != FormatVersionV5 {
		return fmt.Errorf("devices require stack format 0.5")
	}
	descriptors := make(map[string]domain.DeviceDescriptor)
	for _, name := range SortedKeys(c.Devices) {
		configured := c.Devices[name]
		if !device.ValidName(name) || strings.TrimSpace(configured.Build) == "" {
			return fmt.Errorf("device %q requires a local name and build directory", name)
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
		if len(vm.Devices) > 1 {
			return fmt.Errorf("VM %q supports one native device in this prototype", name)
		}
		for _, binding := range SortedKeys(vm.Devices) {
			attachment := vm.Devices[binding]
			if !device.ValidName(binding) {
				return fmt.Errorf("VM %q device binding %q is invalid", name, binding)
			}
			d, ok := descriptors[attachment.Source]
			if !ok {
				return fmt.Errorf("VM %q references unknown device %q", name, attachment.Source)
			}
			if !slices.Contains(d.Ports, attachment.Port) {
				return fmt.Errorf("VM %q device %q references unknown port %q", name, attachment.Source, attachment.Port)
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
		if a.Name != b.Name || a.DeviceID != b.DeviceID || a.Port != b.Port || a.Library != b.Library {
			return false
		}
	}
	return true
}
