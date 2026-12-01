// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stack

import (
	"strings"
	"testing"
)

const v1PassthroughStack = `version: "1.0"
name: _lab
devices:
  _gpu:
    type: passthrough
    functions:
      _graphics: {host_pci_address: "0000:41:00.0"}
      _audio: {host_pci_address: "0000:41:00.1"}
machines:
  _node:
    image: base
    devices:
      _gpu:
        source: _gpu
        functions:
          _graphics: {pci_address: "0000:03:00.0"}
          _audio: {pci_address: "0000:03:00.1"}
      _other:
        device: {type: passthrough, host_pci_address: "0000:61:00.0"}
        pci_address: "0000:04:00.0"
`

func TestV1PassthroughRoundTrip(t *testing.T) {
	c, err := decode("vm.yaml", []byte(v1PassthroughStack))
	if err != nil {
		t.Fatal(err)
	}
	if c.Devices["_gpu"].Type != "passthrough" || len(c.Devices["_gpu"].Functions) != 2 || c.VMs["_node"].InlineDevices["_other"].Config.HostPCIAddress != "0000:61:00.0" {
		t.Fatal("passthrough definition lost")
	}
	data, err := Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	again, err := decode("vm.yaml", data)
	if err != nil {
		t.Fatal(err)
	}
	output, err := Marshal(again)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != string(output) || !strings.Contains(string(data), "type: passthrough") {
		t.Fatal("unstable passthrough normalization")
	}
	if err := c.RequireRuntimeSupport("up"); err == nil {
		t.Fatal("schema change enabled unsupported 1.0 runtime")
	}
}

func TestV1PassthroughRejectsInvalidOwnershipAndPlacement(t *testing.T) {
	cases := []struct{ name, old, replacement, want string }{
		{"no alias", "type: passthrough", "type: physical", "/devices/_gpu/type"},
		{"duplicate host", "0000:61:00.0", "0000:41:00.0", "host PCI address 0000:41:00.0 is already declared"},
		{"unknown function", "_audio: {pci_address:", "_usb: {pci_address:", "passthrough attachment references an unknown function"},
		{"guest collision", "0000:03:00.1", "0000:03:00.0", "PCI address 0000:03:00.0 is already assigned"},
		{"missing zero", "0000:03:00.0", "0000:03:00.2", "requires function zero"},
		{"forbidden empty port", "source: _gpu", "source: _gpu\n        port: pci0", "passthrough attachments cannot declare"},
		{"forbidden empty network", "source: _gpu", "source: _gpu\n        network: ''", "passthrough attachments cannot declare"},
		{"forbidden empty lifecycle", "source: _gpu", "source: _gpu\n        lifecycle: []", "passthrough attachments cannot declare"},
		{"scalar guest placement", "source: _gpu", "source: _gpu\n        pci_address: ''", "/machines/_node/devices/_gpu"},
		{"package on passthrough", "type: passthrough\n", "type: passthrough\n    image: registry.example/gpu:v1\n", "/devices/_gpu"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := decode("vm.yaml", []byte(strings.ReplaceAll(v1PassthroughStack, tc.old, tc.replacement)))
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v; want %s", err, tc.want)
			}
		})
	}
}

func TestV1PassthroughPartialPlacementAttachesAllFunctions(t *testing.T) {
	data := strings.Replace(v1PassthroughStack, "          _graphics: {pci_address: \"0000:03:00.0\"}\n", "", 1)
	c, err := decode("vm.yaml", []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Devices["_gpu"].Functions) != 2 || c.VMs["_node"].Devices["_gpu"].Functions["_graphics"].PCIAddress != "" {
		t.Fatal("omitted placement changed membership")
	}
}

func TestV1PassthroughExclusiveBundle(t *testing.T) {
	data := v1PassthroughStack + "  _second:\n    image: base\n    devices:\n      _gpu: {source: _gpu}\n"
	_, err := decode("vm.yaml", []byte(data))
	if err == nil || !strings.Contains(err.Error(), "passthrough device is already attached") {
		t.Fatalf("got %v", err)
	}
}

func TestV1NamedEmulatedDeviceStillRequiresPort(t *testing.T) {
	_, err := decode("vm.yaml", []byte(`version: "1.0"
name: _lab
devices:
  _nic: {image: registry.example/nic:v1}
machines:
  _node:
    image: base
    devices:
      _nic: {source: _nic}
`))
	if err == nil || !strings.Contains(err.Error(), "/machines/_node/devices/_nic/port") || !strings.Contains(err.Error(), "emulated device attachments require port") {
		t.Fatalf("got %v", err)
	}
}
