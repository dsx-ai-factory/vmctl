// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package stack

import (
	"fmt"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestPhysicalDeviceFormatsAndRoundTrip(t *testing.T) {
	for _, version := range []string{"0.5", "0.6", "0.7"} {
		t.Run(version, func(t *testing.T) {
			path, _ := deviceStack(t)
			data := fmt.Sprintf(`version: %q
name: dual-gpu
devices:
  gpu-a: {type: passthrough, host_pci_address: "0000:41:00.0"}
  gpu-b: {type: passthrough, host_pci_address: "0000:61:00.0"}
  nic: {build: ./simple}
vms:
  node-a:
    image: base
    devices:
      gpu: {source: gpu-a, pci_address: "0000:01:00.0"}
      nic: {source: nic, port: left}
  node-b:
    image: base
    devices:
      gpu: {source: gpu-b}
`, version)
			config, err := decode(path, []byte(data))
			if err != nil {
				t.Fatal(err)
			}
			if err := config.Validate(); err != nil {
				t.Fatal(err)
			}
			if config.Devices["gpu-a"].Type != "passthrough" {
				t.Fatal("passthrough type was not retained")
			}
			if config.Devices["nic"].Type != "emulated" {
				t.Fatal("legacy emulated default lost")
			}
			encoded, err := Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(string(encoded), "type: passthrough") || strings.Contains(string(encoded), "type: physical") {
				t.Fatalf("incorrect normalized device type: %s", encoded)
			}
			again, err := decode(path, encoded)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), "port: \"\"") {
				t.Fatal("normalized passthrough attachment emitted port")
			}
			if !reflect.DeepEqual(config.Devices, again.Devices) || !reflect.DeepEqual(config.VMs, again.VMs) {
				t.Fatal("device round trip changed configuration")
			}
		})
	}
}

func TestPhysicalDeviceValidation(t *testing.T) {
	cases := []struct{ declaration, binding, extra, want string }{
		{`{type: unknown}`, `{source: gpu}`, "", "device type must be passthrough or emulated\n  device: gpu"},
		{`{type: passthrough}`, `{source: gpu}`, "", "host PCI address is invalid\n  hint: use a lowercase full PCI address such as 0000:41:00.0"},
		{`{type: passthrough, host_pci_address: "0000:41:00.0", image: example.com/gpu:v1}`, `{source: gpu}`, "", "passthrough devices cannot declare build, image, or parameters\n  device: gpu"},
		{`{type: emulated, host_pci_address: "0000:41:00.0"}`, `{source: gpu}`, "", "emulated devices cannot declare host_pci_address\n  device: gpu"},
		{`{type: passthrough, host_pci_address: "0000:41:00.0"}`, `{source: gpu, port: gpu}`, "", "passthrough attachments cannot declare port, network, or lifecycle\n  device: gpu"},
		{`{type: passthrough, host_pci_address: "0000:41:00.0"}`, `{source: gpu}`, "      gpu2: {source: gpu}\n", "passthrough device is attached more than once\n  device: gpu\n  VM: node\n  existing VM: node"},
	}
	for _, tc := range cases {
		t.Run(tc.want, func(t *testing.T) {
			data := "version: \"0.5\"\nname: lab\ndevices:\n  gpu: " + tc.declaration + "\nvms:\n  node:\n    image: base\n    devices:\n      gpu: " + tc.binding + "\n" + tc.extra
			config, err := decode(filepath.Join(t.TempDir(), "vm.yaml"), []byte(data))
			if err == nil {
				err = config.Validate()
			}
			if err == nil || err.Error() != tc.want {
				t.Fatalf("got %v; want %s", err, tc.want)
			}
		})
	}
	for _, field := range []string{"type: true", "host_pci_address: 123"} {
		_, err := decode("vm.yaml", []byte("version: \"0.5\"\ndevices:\n  gpu: {"+field+"}\n"))
		if err == nil || !strings.Contains(err.Error(), "must be a string") {
			t.Fatalf("coerced %s: %v", field, err)
		}
	}
}

func TestPhysicalDeviceDuplicateDeclarationsAndConsumers(t *testing.T) {
	data := `version: "0.5"
name: lab
devices:
  gpu: {type: passthrough, host_pci_address: "0000:41:00.0"}
  other: {type: passthrough, host_pci_address: "0000:41:00.0"}
`
	config, err := decode("vm.yaml", []byte(data))
	if err == nil {
		err = config.Validate()
	}
	want := "host PCI address is declared more than once\n  device: other\n  existing device: gpu\n  host PCI address: 0000:41:00.0"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v; want %s", err, want)
	}
	config.Version = "0.5"
	config.Name = "lab"
	config.Devices = map[string]DeviceConfig{"gpu": {Type: "passthrough", HostPCIAddress: "0000:41:00.0"}}
	config.VMs = map[string]VMConfig{"a": {Image: "base", Devices: map[string]VMDeviceConfig{"gpu": {Source: "gpu"}}}, "b": {Image: "base", Devices: map[string]VMDeviceConfig{"gpu": {Source: "gpu"}}}}
	if err := config.Validate(); err == nil || !strings.Contains(err.Error(), "existing VM: a") {
		t.Fatalf("duplicate consumers: %v", err)
	}
}

func TestPhysicalFieldsRejectEmptyForbiddenValues(t *testing.T) {
	for _, field := range []string{`image: ""`, `build: ""`, `parameters: {}`} {
		data := "version: \"0.5\"\nname: lab\ndevices:\n  gpu: {type: passthrough, host_pci_address: \"0000:41:00.0\", " + field + "}\n"
		if _, err := decode("vm.yaml", []byte(data)); err == nil || !strings.Contains(err.Error(), "passthrough") {
			t.Fatalf("expected passthrough field rejection for %s, got %v", field, err)
		}
	}
	for _, field := range []string{`port: ""`, `network: ""`, `lifecycle: []`} {
		data := "version: \"0.5\"\nname: lab\ndevices:\n  gpu: {type: passthrough, host_pci_address: \"0000:41:00.0\"}\nvms:\n  node:\n    image: base\n    devices:\n      gpu: {source: gpu, " + field + "}\n"
		if _, err := decode("vm.yaml", []byte(data)); err == nil || !strings.Contains(err.Error(), "passthrough") {
			t.Fatalf("expected passthrough field rejection for %s, got %v", field, err)
		}
	}
}

func TestEmulatedDeviceRejectsEmptyHostAddress(t *testing.T) {
	_, err := decode("vm.yaml", []byte(`version: "0.5"
name: lab
devices:
  nic: {image: example.com/nic:latest, host_pci_address: ""}
`))
	want := "emulated devices cannot declare host_pci_address\n  device: nic"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v; want %s", err, want)
	}
}

func TestPhysicalDeviceTypeIsNotAnAlias(t *testing.T) {
	for _, declaration := range []string{
		`{type: physical, host_pci_address: "0000:41:00.0"}`,
		`{type: physical, functions: {graphics: {host_pci_address: "0000:41:00.0"}}}`,
	} {
		config, err := decode("vm.yaml", []byte("version: \"0.7\"\nname: lab\ndevices:\n  gpu: "+declaration+"\n"))
		if err == nil {
			err = config.Validate()
		}
		want := "device type must be passthrough or emulated\n  device: gpu"
		if err == nil || err.Error() != want {
			t.Fatalf("got %v; want %s", err, want)
		}
	}
}
