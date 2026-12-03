// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stack

import (
	"fmt"
	"github.com/NVIDIA/vmctl/internal/pciplan"
	"reflect"
	"strings"
	"testing"
)

const groupedPhysicalStack = `version: "0.7"
name: workstation
devices:
  gpu:
    type: passthrough
    functions:
      graphics: {host_pci_address: "0000:41:00.0"}
      audio: {host_pci_address: "0000:41:00.1"}
vms:
  desktop:
    image: base
    devices:
      gpu:
        source: gpu
        functions:
          graphics: {pci_address: "0000:03:00.0"}
          audio: {pci_address: "0000:03:00.1"}
`

func TestPhysicalFunctionsRoundTrip(t *testing.T) {
	config, err := decode("vm.yaml", []byte(groupedPhysicalStack))
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
	encoded, err := Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	again, err := decode("vm.yaml", encoded)
	if err != nil {
		t.Fatal(err)
	}
	if err := again.Validate(); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(config.Devices, again.Devices) || !reflect.DeepEqual(config.VMs, again.VMs) {
		t.Fatal("grouped functions changed during normalization")
	}
}

func TestPhysicalFunctionsValidation(t *testing.T) {
	declaration := `{type: passthrough, functions: {graphics: {host_pci_address: "0000:41:00.0"}, audio: {host_pci_address: "0000:41:00.1"}}}`
	cases := []struct{ name, device, binding, want string }{
		{"empty", `{type: passthrough, functions: {}}`, `{source: gpu}`, "passthrough functions must be a nonempty mapping\n  device: gpu"},
		{"null", `{type: passthrough, functions: null}`, `{source: gpu}`, "passthrough functions must be a nonempty mapping\n  device: gpu"},
		{"mixed", `{type: passthrough, host_pci_address: "", functions: {graphics: {host_pci_address: "0000:41:00.0"}}}`, `{source: gpu}`, "passthrough devices cannot combine host_pci_address and functions\n  device: gpu"},
		{"emulated", `{image: example.com/nic:v1, functions: {}}`, `{source: gpu}`, "emulated devices cannot declare functions\n  device: gpu"},
		{"unknown", declaration, `{source: gpu, functions: {usb: {}}}`, "passthrough attachment references an unknown function\n  device: gpu/usb"},
		{"scalar placement", declaration, `{source: gpu, pci_address: ""}`, "grouped passthrough attachments use functions instead of pci_address\n  device: gpu"},
		{"scalar device", `{type: passthrough, host_pci_address: "0000:41:00.0"}`, `{source: gpu, functions: {}}`, "function placement requires a grouped passthrough device\n  device: gpu"},
		{"null member", `{type: passthrough, functions: {graphics: null}}`, `{source: gpu}`, "passthrough function must be a mapping\n  device: gpu/graphics"},
		{"null placement", declaration, `{source: gpu, functions: {graphics: null}}`, "passthrough function must be a mapping\n  device: gpu/graphics"},
		{"duplicate host", `{type: passthrough, functions: {graphics: {host_pci_address: "0000:41:00.0"}, audio: {host_pci_address: "0000:41:00.0"}}}`, `{source: gpu}`, "host PCI address is declared more than once\n  device: gpu/graphics\n  existing device: gpu/audio\n  host PCI address: 0000:41:00.0"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			data := "version: \"0.7\"\nname: lab\ndevices:\n  gpu: " + tc.device + "\nvms:\n  node:\n    image: base\n    devices:\n      gpu: " + tc.binding + "\n"
			config, err := decode("vm.yaml", []byte(data))
			if err == nil {
				err = config.Validate()
			}
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v; want %s", err, tc.want)
			}
		})
	}
}

func TestPhysicalFunctionsAttachAllMembersWithPartialPlacement(t *testing.T) {
	config, err := decode("vm.yaml", []byte(groupedPhysicalStack))
	if err != nil {
		t.Fatal(err)
	}
	vm := config.VMs["desktop"]
	binding := vm.Devices["gpu"]
	delete(binding.Functions, "graphics")
	vm.Devices["gpu"] = binding
	config.VMs["desktop"] = vm
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
	members, err := config.PhysicalAttachments("desktop", "gpu")
	if err != nil {
		t.Fatal(err)
	}
	if len(members) != 2 || members[0].Name != "gpu/graphics" || members[0].PCIAddress != "" || members[1].Name != "gpu/audio" || members[1].PCIAddress != "0000:03:00.1" {
		t.Fatalf("lost group member or placement: %+v", members)
	}
	// The whole logical source remains exclusively owned by one attachment.
	config.VMs["other"] = vm
	if err := config.Validate(); err == nil {
		t.Fatal("split a passthrough bundle across VMs")
	}
}

func TestPhysicalFunctionNamesMayMatchSchemaFields(t *testing.T) {
	data := strings.ReplaceAll(groupedPhysicalStack, "graphics:", "source:")
	data = strings.ReplaceAll(data, "audio:", "type:")
	config, err := decode("vm.yaml", []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := config.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestPhysicalFunctionsSupportedDeviceFormats(t *testing.T) {
	for _, version := range []string{"0.5", "0.6", "0.7"} {
		t.Run(version, func(t *testing.T) {
			data := strings.Replace(groupedPhysicalStack, `version: "0.7"`, `version: "`+version+`"`, 1)
			config, err := decode("vm.yaml", []byte(data))
			if err != nil {
				t.Fatal(err)
			}
			if err := config.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPhysicalFunctionGuestCollisionAndMissingZero(t *testing.T) {
	for _, tc := range []struct{ old, replacement, want string }{
		{"0000:03:00.1", "0000:03:00.0", "PCI address is assigned more than once"},
		{"0000:03:00.0", "0000:03:00.2", "PCI function zero is missing"},
	} {
		config, err := decode("vm.yaml", []byte(strings.ReplaceAll(groupedPhysicalStack, tc.old, tc.replacement)))
		if err == nil {
			err = config.Validate()
		}
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Fatalf("got %v; want %s", err, tc.want)
		}
	}
}

func TestPhysicalFunctionNamesAreNotSchemaFields(t *testing.T) {
	for _, name := range []string{"env", "parameters", "source", "type", "functions"} {
		t.Run(name, func(t *testing.T) {
			data := strings.ReplaceAll(groupedPhysicalStack, "graphics:", name+":")
			if _, err := decode("vm.yaml", []byte(data)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestPhysicalFunctionsCountAutomaticZeros(t *testing.T) {
	for _, version := range []string{"0.5", "0.6", "0.7"} {
		t.Run(version, func(t *testing.T) {
			data := strings.Replace(groupedPhysicalStack, `version: "0.7"`, `version: "`+version+`"`, 1)
			data = strings.Replace(data, `graphics: {pci_address: "0000:03:00.0"}`, `graphics: {pci_address: "0000:03:00.1"}`, 1)
			data = strings.Replace(data, `audio: {pci_address: "0000:03:00.1"}`, `audio: {pci_address: "0000:04:00.1"}`, 1)
			data = strings.Replace(data, "vms:", "      extra: {host_pci_address: \"0000:41:00.2\"}\nvms:", 1)
			_, err := decode("vm.yaml", []byte(data))
			if err == nil || !strings.Contains(err.Error(), "PCI function zero is missing") {
				t.Fatalf("got %v", err)
			}
			data = strings.Replace(data, "vms:", "      another: {host_pci_address: \"0000:41:00.3\"}\nvms:", 1)
			if _, err := decode("vm.yaml", []byte(data)); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestResourcesNamedFunctionsStillValidateStringFields(t *testing.T) {
	for _, resource := range []string{"vms", "devices"} {
		data := "version: '0.7'\nname: lab\n" + resource + ":\n  functions:\n    image: 123\n"
		_, err := decode("vm.yaml", []byte(data))
		want := "line 5: field \"image\" must be a string"
		if err == nil || err.Error() != want {
			t.Fatalf("%s: got %v; want %s", resource, err, want)
		}
	}
}

func TestSharedFunctionZeroSlotsMatchPlanningOrder(t *testing.T) {
	for _, version := range []string{"0.5", "0.6", "0.7", "1.0"} {
		for _, reverseHost := range []bool{false, true} {
			for _, reverseNames := range []bool{false, true} {
				t.Run(fmt.Sprintf("%s/host=%t/names=%t", version, reverseHost, reverseNames), func(t *testing.T) {
					machineKey := "vms"
					if version == "1.0" {
						machineKey = "machines"
					}
					host1, host2 := "0000:41:00.0", "0000:41:00.1"
					if reverseHost {
						host1, host2 = host2, host1
					}
					guest1, guest2 := "0000:03:00.1", "0000:04:00.1"
					if reverseNames {
						guest1, guest2 = guest2, guest1
					}
					data := fmt.Sprintf(`version: "%s"
name: lab
devices:
  a:
    type: passthrough
    functions:
      a1: {host_pci_address: "%s"}
      a2: {host_pci_address: "%s"}
      a3: {host_pci_address: "0000:41:00.2"}
  b:
    type: passthrough
    functions:
      b1: {host_pci_address: "0000:61:00.0"}
      b2: {host_pci_address: "0000:61:00.1"}
%s:
  node:
    image: base
    devices:
      a:
        source: a
        functions:
          a1: {pci_address: "%s"}
          a2: {pci_address: "%s"}
      b:
        source: b
        functions:
          b1: {pci_address: "0000:04:00.2"}
`, version, host1, host2, machineKey, guest1, guest2)
					c, err := decode("vm.yaml", []byte(data))
					if err != nil {
						t.Fatal(err)
					}
					var inventory []pciplan.Device
					for _, binding := range SortedKeys(c.VMs["node"].Devices) {
						attached, err := c.PhysicalAttachments("node", binding)
						if err != nil {
							t.Fatal(err)
						}
						for _, d := range attached {
							inventory = append(inventory, pciplan.Device{ID: d.Name, Group: d.PCIGroup(), Requested: d.PCIAddress})
						}
					}
					layout, err := pciplan.Plan("node", inventory, nil)
					if err != nil {
						t.Fatal(err)
					}
					for id, want := range map[string]string{"a/a3": "0000:03:00.0", "b/b2": "0000:04:00.0"} {
						got, err := layout.Lookup(id)
						if err != nil {
							t.Fatal(err)
						}
						if got.Address.String() != want {
							t.Fatalf("%s: got %s; want %s", id, got.Address.String(), want)
						}
					}
				})
			}
		}
	}
}
