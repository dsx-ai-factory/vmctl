// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stack

import (
	"context"
	"fmt"
	"maps"
	"os"
	"reflect"
	"slices"
	"strings"

	"github.com/NVIDIA/vmctl/internal/device"
	"github.com/NVIDIA/vmctl/internal/diagnostic"
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/ociregistry"
	"github.com/NVIDIA/vmctl/internal/pciplan"
	"gopkg.in/yaml.v3"
)

type PhysicalFunctionConfig struct {
	HostPCIAddress string `yaml:"host_pci_address"`
}
type VMFunctionConfig struct {
	PCIAddress string `yaml:"pci_address,omitempty"`
}

type DeviceConfig struct {
	Functions      map[string]PhysicalFunctionConfig `yaml:"functions,omitempty"`
	Type           string                            `yaml:"type,omitempty"`
	HostPCIAddress string                            `yaml:"host_pci_address,omitempty"`
	Parameters     map[string]string                 `yaml:"parameters,omitempty"`
	Build          string                            `yaml:"build,omitempty"`
	Image          string                            `yaml:"image,omitempty"`
}
type VMDeviceConfig struct {
	Functions  map[string]VMFunctionConfig `yaml:"functions,omitempty"`
	Network    string                      `yaml:"network,omitempty"`
	PCIAddress string                      `yaml:"pci_address,omitempty"`
	Lifecycle  []string                    `yaml:"lifecycle,omitempty"`
	Source     string                      `yaml:"source"`
	Port       string                      `yaml:"port,omitempty"`
}

func validateDeviceType(name, kind string) error {
	if kind != "" && kind != "emulated" && kind != "passthrough" {
		return deviceConfigError(name, "device type must be passthrough or emulated")
	}
	return nil
}

func (c Config) validateDevices() error {
	if len(c.Devices) != 0 && c.Version != FormatVersionV5 && c.Version != FormatVersionV6 && c.Version != FormatVersionV7 {
		return fmt.Errorf("devices require stack format 0.5")
	}
	hostOwners := make(map[string]string)
	for _, name := range SortedKeys(c.Devices) {
		configured := c.Devices[name]
		if !device.ValidName(name) {
			return fmt.Errorf("device %q requires a valid local name", name)
		}
		if err := validateDeviceType(name, configured.Type); err != nil {
			return err
		}
		if configured.Type == "passthrough" {
			if configured.Build != "" || configured.Image != "" || len(configured.Parameters) != 0 {
				return deviceConfigError(name, "passthrough devices cannot declare build, image, or parameters")
			}
			functions, err := configured.physicalFunctions(name)
			if err != nil {
				return err
			}
			for _, function := range SortedKeys(functions) {
				address := functions[function].HostPCIAddress
				ownerName := name
				if function != "" {
					ownerName += "/" + function
				}
				if owner, exists := hostOwners[address]; exists {
					return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "host PCI address is declared more than once", Fields: []diagnostic.Field{{Label: "device", Value: ownerName}, {Label: "existing device", Value: owner}, {Label: "host PCI address", Value: address}}}
				}
				hostOwners[address] = ownerName
			}
			continue
		}
		if configured.Functions != nil {
			return deviceConfigError(name, "emulated devices cannot declare functions")
		}
		if configured.HostPCIAddress != "" {
			return deviceConfigError(name, "emulated devices cannot declare host_pci_address")
		}
		if (configured.Build == "") == (configured.Image == "") || (strings.TrimSpace(configured.Build) == "" && strings.TrimSpace(configured.Image) == "") {
			return fmt.Errorf("device %q requires exactly one of build or image", name)
		}
		if configured.Image != "" {
			if _, err := ociregistry.ParseReference(configured.Image, false); err != nil {
				return fmt.Errorf("device %q image: %w", name, err)
			}
			continue
		}
		// The interface comes from the built package; ports are checked during planning.
		if info, err := os.Stat(configured.Build); err != nil || !info.IsDir() {
			return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device build source is not a directory",
				Fields: []diagnostic.Field{{Label: "device", Value: name}, {Label: "expected path", Value: configured.Build}},
				Hint:   "set build to the device's Go main package directory, relative to the stack file", Cause: err}
		}
	}
	owners := make(map[string]string)
	for _, name := range SortedKeys(c.VMs) {
		vm := c.VMs[name]
		if len(vm.Devices) != 0 && c.Version != FormatVersionV5 && c.Version != FormatVersionV6 && c.Version != FormatVersionV7 {
			return fmt.Errorf("VM %q devices require stack format 0.5", name)
		}
		addresses := map[pciplan.Address]string{}
		byBinding := map[string]pciplan.Address{}
		automatic := map[string]int{}
		for _, binding := range SortedKeys(vm.Devices) {
			attachment := vm.Devices[binding]
			placements := map[string]string{binding: attachment.PCIAddress}
			declaration := c.Devices[attachment.Source]
			if declaration.Type == "passthrough" {
				functions, err := c.PhysicalAttachments(name, binding)
				if err != nil {
					return err
				}
				placements = make(map[string]string)
				for _, function := range functions {
					placements[function.Name] = function.PCIAddress
					if declaration.Functions != nil && function.PCIAddress == "" {
						automatic[binding]++
					}
				}
			} else if attachment.Functions != nil {
				return deviceConfigError(attachment.Source, "emulated attachments cannot declare functions")
			}
			for _, member := range SortedKeys(placements) {
				address := placements[member]
				if address == "" {
					continue
				}
				parsed, err := pciplan.Parse(address)
				if err != nil {
					return fmt.Errorf("VM %q attachment %q: %w", name, member, err)
				}
				if owner, ok := addresses[parsed]; ok {
					return pciplan.Collision(name, parsed, member, owner)
				}
				addresses[parsed] = member
				byBinding[member] = parsed
			}
		}
		// As in format 1.0, each automatic member can supply only one
		// missing function zero. Reserve these before checking any sibling.
		members := SortedKeys(byBinding)
		slices.SortStableFunc(members, func(a, b string) int {
			groupA, _, _ := strings.Cut(a, "/")
			groupB, _, _ := strings.Cut(b, "/")
			if groupA != groupB {
				return strings.Compare(groupA, groupB)
			}
			return strings.Compare(byBinding[a].String(), byBinding[b].String())
		})
		for _, member := range members {
			binding, _, grouped := strings.Cut(member, "/")
			if !grouped || automatic[binding] == 0 {
				continue
			}
			zero := byBinding[member]
			zero.Function = 0
			if _, exists := addresses[zero]; !exists {
				addresses[zero] = binding + " automatic function"
				automatic[binding]--
			}
		}
		for _, binding := range SortedKeys(byBinding) {
			address := byBinding[binding]
			if address.Function != 0 {
				zero := address
				zero.Function = 0
				if _, ok := addresses[zero]; !ok {
					return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "PCI function zero is missing", Fields: []diagnostic.Field{{Label: "machine", Value: name}, {Label: "device", Value: binding}, {Label: "expected PCI address", Value: zero.String()}}, Hint: "assign function zero before using other functions of the same slot"}
				}
			}
		}
		for _, binding := range SortedKeys(vm.Devices) {
			attachment := vm.Devices[binding]
			if attachment.Network != "" {
				if _, ok := c.Networks[attachment.Network]; !ok {
					return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "device uplink references an unknown network", Fields: []diagnostic.Field{{Label: "VM", Value: name}, {Label: "attachment", Value: binding}, {Label: "network", Value: attachment.Network}}}
				}
			}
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
			if c.Devices[attachment.Source].Type == "passthrough" {
				if attachment.Port != "" || attachment.Network != "" || len(attachment.Lifecycle) != 0 {
					return deviceConfigError(attachment.Source, "passthrough attachments cannot declare port, network, or lifecycle")
				}
				key := attachment.Source
				if owner, exists := owners[key]; exists {
					return &diagnostic.Error{Code: diagnostic.CodeConflict, Summary: "passthrough device is attached more than once", Fields: []diagnostic.Field{{Label: "device", Value: key}, {Label: "VM", Value: name}, {Label: "existing VM", Value: owner}}}
				}
				owners[key] = name
				continue
			}
			if !device.ValidName(attachment.Port) {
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
	if version == FormatVersionV5 || version == FormatVersionV6 || version == FormatVersionV7 || document.Kind != yaml.DocumentNode || len(document.Content) == 0 {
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
	byName := make(map[string]domain.DeviceAttachment, len(right))
	for _, attachment := range right {
		if _, duplicate := byName[attachment.Name]; duplicate {
			return false
		}
		byName[attachment.Name] = attachment
	}
	for _, a := range left {
		b, exists := byName[a.Name]
		if !exists || !maps.Equal(a.Parameters, b.Parameters) || a.DeviceID != b.DeviceID || a.Port != b.Port || a.PCIAddress != b.PCIAddress || a.Library != b.Library || a.Source != b.Source || !reflect.DeepEqual(a.Descriptor, b.Descriptor) || !sameLifecycleGrants(a.Lifecycle, b.Lifecycle) {
			return false
		}
		delete(byName, a.Name)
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
			if update.Expected.ImageDigest != update.Desired.ImageDigest || update.Expected.Library != update.Desired.Library || !maps.Equal(update.Expected.Parameters, update.Desired.Parameters) {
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
				result[i].Parameters = maps.Clone(update.Desired.Parameters)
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

func deviceConfigError(name, summary string) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: summary, Fields: []diagnostic.Field{{Label: "device", Value: name}}}
}

func samePhysicalAttachments(a, b []domain.PhysicalDeviceAttachment) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i].Name != b[i].Name || a[i].Source != b[i].Source || a[i].HostPCIAddress != b[i].HostPCIAddress || a[i].PCIAddress != b[i].PCIAddress {
			return false
		}
	}
	return true
}

// Inspect key presence as well as values: empty package or port fields are
// still invalid on a passthrough declaration or attachment.
func validatePhysicalFieldPresence(document *yaml.Node, config Config) error {
	if len(document.Content) == 0 {
		return nil
	}
	root := document.Content[0]
	for _, name := range SortedKeys(config.Devices) {
		if err := validateDeviceType(name, config.Devices[name].Type); err != nil {
			return err
		}
	}
	if err := validateFunctionFieldPresence(root, config); err != nil {
		return err
	}
	declarations := stackMappingValue(root, "devices")
	if declarations != nil {
		for i := 0; i+1 < len(declarations.Content); i += 2 {
			name, declaration := declarations.Content[i].Value, declarations.Content[i+1]
			if config.Devices[name].Type != "passthrough" {
				if stackMappingValue(declaration, "host_pci_address") != nil {
					return deviceConfigError(name, "emulated devices cannot declare host_pci_address")
				}
				continue
			}
			for _, field := range []string{"build", "image", "parameters"} {
				if stackMappingValue(declaration, field) != nil {
					return deviceConfigError(name, "passthrough devices cannot declare build, image, or parameters")
				}
			}
		}
	}
	vms := stackMappingValue(root, "vms")
	if vms == nil {
		return nil
	}
	for i := 0; i+1 < len(vms.Content); i += 2 {
		name, vm := vms.Content[i].Value, vms.Content[i+1]
		bindings := stackMappingValue(vm, "devices")
		if bindings == nil {
			continue
		}
		for j := 0; j+1 < len(bindings.Content); j += 2 {
			binding, attachment := bindings.Content[j].Value, bindings.Content[j+1]
			source := config.VMs[name].Devices[binding].Source
			if config.Devices[source].Type != "passthrough" {
				continue
			}
			for _, field := range []string{"port", "network", "lifecycle"} {
				if stackMappingValue(attachment, field) != nil {
					return deviceConfigError(source, "passthrough attachments cannot declare port, network, or lifecycle")
				}
			}
		}
	}
	return nil
}
func stackMappingValue(node *yaml.Node, key string) *yaml.Node {
	if node == nil || node.Kind != yaml.MappingNode {
		return nil
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		if node.Content[i].Value == key {
			return node.Content[i+1]
		}
	}
	return nil
}
