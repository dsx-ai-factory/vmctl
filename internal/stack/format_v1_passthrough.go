// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stack

import "fmt"

type v1FunctionGroup struct {
	pointer   string
	addresses []string
	automatic int
}

// Cross-reference constraints cannot be expressed by the structural schema:
// named attachments inherit their kind from the referenced device definition.
func (c Config) validateV1Passthrough() error {
	hosts := map[string]string{}
	claim := func(definition DeviceDefinition, pointer string) error {
		d := definition.Config
		if d.Type != "passthrough" {
			return nil
		}
		functions := d.Functions
		if functions == nil {
			functions = map[string]PhysicalFunctionConfig{"": {HostPCIAddress: d.HostPCIAddress}}
		}
		for _, name := range SortedKeys(functions) {
			field := pointer + "/host_pci_address"
			if name != "" {
				field = pointer + v1Path("functions", name, "host_pci_address")
			}
			address := functions[name].HostPCIAddress
			if previous, exists := hosts[address]; exists {
				return c.v1Problem(field, fmt.Sprintf("host PCI address %s is already declared at %s", address, previous), nil)
			}
			hosts[address] = field
		}
		return nil
	}
	for _, name := range SortedKeys(c.DeviceDefinitions) {
		if err := claim(c.DeviceDefinitions[name], v1Path("devices", name)); err != nil {
			return err
		}
	}
	owners := map[string]string{}
	for _, machine := range SortedKeys(c.VMs) {
		vm := c.VMs[machine]
		for _, binding := range SortedKeys(vm.Devices) {
			attachment := vm.Devices[binding]
			pointer := v1Path("machines", machine, "devices", binding)
			wire := v1Map(v1Map(v1Map(v1Map(c.v1Document.Value["machines"])[machine])["devices"])[binding])
			definition, inline := vm.InlineDevices[binding]
			if inline {
				if err := claim(definition, pointer+"/device"); err != nil {
					return err
				}
			} else {
				var exists bool
				definition, exists = c.DeviceDefinitions[attachment.Source]
				if !exists {
					return c.v1Problem(pointer+"/source", fmt.Sprintf("device %q is not declared", attachment.Source), nil)
				}
			}
			if definition.Config.Type != "passthrough" {
				if _, exists := wire["port"]; !exists {
					return c.v1Problem(pointer+"/port", "emulated device attachments require port", nil)
				}
				if _, exists := wire["functions"]; exists {
					return c.v1Problem(pointer+"/functions", "emulated attachments cannot declare functions", nil)
				}
				continue
			}
			if !inline {
				if previous, exists := owners[attachment.Source]; exists {
					return c.v1Problem(pointer+"/source", fmt.Sprintf("passthrough device is already attached at %s", previous), nil)
				}
				owners[attachment.Source] = pointer
			}
			for _, forbidden := range []string{"port", "network", "lifecycle"} {
				if _, exists := wire[forbidden]; exists {
					return c.v1Problem(pointer+"/"+forbidden, "passthrough attachments cannot declare port, network, or lifecycle", nil)
				}
			}
			if definition.Config.Functions == nil {
				if _, exists := wire["functions"]; exists {
					return c.v1Problem(pointer+"/functions", "function placement requires a grouped passthrough device", nil)
				}
				continue
			}
			if _, exists := wire["pci_address"]; exists {
				return c.v1Problem(pointer+"/pci_address", "grouped passthrough attachments use functions instead of pci_address", nil)
			}
			for _, function := range SortedKeys(attachment.Functions) {
				if _, exists := definition.Config.Functions[function]; !exists {
					return c.v1Problem(pointer+v1Path("functions", function), "passthrough attachment references an unknown function", nil)
				}
			}
		}
	}
	return nil
}
