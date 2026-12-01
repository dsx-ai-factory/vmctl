// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stack

import (
	"fmt"
	"slices"
	"strings"

	"github.com/NVIDIA/vmctl/internal/device"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/physicalpci"
	"gopkg.in/yaml.v3"
)

func (d DeviceConfig) physicalFunctions(name string) (map[string]PhysicalFunctionConfig, error) {
	if d.Functions == nil {
		if err := physicalpci.ValidateAddress(d.HostPCIAddress); err != nil {
			return nil, err
		}
		return map[string]PhysicalFunctionConfig{"": {HostPCIAddress: d.HostPCIAddress}}, nil
	}
	if d.HostPCIAddress != "" {
		return nil, deviceConfigError(name, "passthrough devices cannot combine host_pci_address and functions")
	}
	if len(d.Functions) == 0 {
		return nil, deviceConfigError(name, "passthrough functions must be a nonempty mapping")
	}
	for _, function := range SortedKeys(d.Functions) {
		if !device.ValidName(function) {
			return nil, deviceConfigError(name+"/"+function, "passthrough function name is invalid")
		}
		if err := physicalpci.ValidateAddress(d.Functions[function].HostPCIAddress); err != nil {
			return nil, fmt.Errorf("passthrough function %q: %w", name+"/"+function, err)
		}
	}
	return d.Functions, nil
}

// PhysicalAttachments expands a logical binding into independently reserved PCI
// functions. The slash-delimited member name is durable and cannot collide with
// a scalar binding, whose name cannot contain slashes. No state migration is
// needed: existing reservations already store names and restore data per BDF.
func (c Config) PhysicalAttachments(vm, binding string) ([]domain.PhysicalDeviceAttachment, error) {
	attachment := c.VMs[vm].Devices[binding]
	declaration := c.Devices[attachment.Source]
	functions, err := declaration.physicalFunctions(attachment.Source)
	if err != nil {
		return nil, err
	}
	if declaration.Functions == nil && attachment.Functions != nil {
		return nil, deviceConfigError(attachment.Source, "function placement requires a grouped passthrough device")
	}
	if declaration.Functions != nil && attachment.PCIAddress != "" {
		return nil, deviceConfigError(attachment.Source, "grouped passthrough attachments use functions instead of pci_address")
	}
	for _, function := range SortedKeys(attachment.Functions) {
		if _, ok := functions[function]; !ok {
			return nil, deviceConfigError(attachment.Source+"/"+function, "passthrough attachment references an unknown function")
		}
	}
	names := SortedKeys(functions)
	// Host BDF order gives the graphics function precedence over its audio peer
	// regardless of the chosen names or YAML mapping order.
	slices.SortFunc(names, func(a, b string) int {
		return strings.Compare(functions[a].HostPCIAddress, functions[b].HostPCIAddress)
	})
	result := make([]domain.PhysicalDeviceAttachment, 0, len(names))
	for _, function := range names {
		name, address := binding, attachment.PCIAddress
		if function != "" {
			name += "/" + function
			address = attachment.Functions[function].PCIAddress
		}
		result = append(result, domain.PhysicalDeviceAttachment{Name: name, Source: c.Name + "/" + attachment.Source, HostPCIAddress: functions[function].HostPCIAddress, PCIAddress: address})
	}
	return result, nil
}

// An omitted member placement may supply function zero. The hardware planner
// validates the complete layout after automatic placement, before any launch.
func hasAutomaticPhysicalFunction(c Config, vm VMConfig, member string) bool {
	binding, _, grouped := strings.Cut(member, "/")
	if !grouped {
		return false
	}
	attachment := vm.Devices[binding]
	for name := range c.Devices[attachment.Source].Functions {
		if attachment.Functions[name].PCIAddress == "" {
			return true
		}
	}
	return false
}

func validateFunctionFieldPresence(root *yaml.Node, config Config) error {
	declarations := stackMappingValue(root, "devices")
	if declarations != nil {
		for i := 0; i+1 < len(declarations.Content); i += 2 {
			name, node := declarations.Content[i].Value, declarations.Content[i+1]
			functions := stackMappingValue(node, "functions")
			if functions == nil {
				continue
			}
			if config.Devices[name].Type != "passthrough" {
				return deviceConfigError(name, "emulated devices cannot declare functions")
			}
			if stackMappingValue(node, "host_pci_address") != nil {
				return deviceConfigError(name, "passthrough devices cannot combine host_pci_address and functions")
			}
			if functions.Kind != yaml.MappingNode || len(functions.Content) == 0 {
				return deviceConfigError(name, "passthrough functions must be a nonempty mapping")
			}
			if err := validateFunctionMapping(name, functions); err != nil {
				return err
			}
		}
	}
	vms := stackMappingValue(root, "vms")
	if vms == nil {
		return nil
	}
	for i := 0; i+1 < len(vms.Content); i += 2 {
		vm, node := vms.Content[i].Value, vms.Content[i+1]
		bindings := stackMappingValue(node, "devices")
		if bindings == nil {
			continue
		}
		for j := 0; j+1 < len(bindings.Content); j += 2 {
			binding, node := bindings.Content[j].Value, bindings.Content[j+1]
			source := config.VMs[vm].Devices[binding].Source
			declaration := config.Devices[source]
			functions := stackMappingValue(node, "functions")
			if declaration.Type == "passthrough" && declaration.Functions != nil && stackMappingValue(node, "pci_address") != nil {
				return deviceConfigError(source, "grouped passthrough attachments use functions instead of pci_address")
			}
			if functions == nil {
				continue
			}
			if declaration.Type != "passthrough" {
				return deviceConfigError(source, "emulated attachments cannot declare functions")
			}
			if declaration.Functions == nil {
				return deviceConfigError(source, "function placement requires a grouped passthrough device")
			}
			if functions.Kind != yaml.MappingNode {
				return deviceConfigError(source, "passthrough function placements must be a mapping")
			}
			if err := validateFunctionMapping(source, functions); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateFunctionMapping(deviceName string, functions *yaml.Node) error {
	for i := 0; i+1 < len(functions.Content); i += 2 {
		key, value := functions.Content[i], functions.Content[i+1]
		if key.Tag != "!!str" || !device.ValidName(key.Value) {
			return deviceConfigError(deviceName+"/"+key.Value, "passthrough function name is invalid")
		}
		if value.Kind != yaml.MappingNode {
			return deviceConfigError(deviceName+"/"+key.Value, "passthrough function must be a mapping")
		}
	}
	return nil
}
