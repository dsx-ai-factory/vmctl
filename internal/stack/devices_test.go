// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package stack

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func TestMultipleDeviceStackBindings(t *testing.T) {
	for _, count := range []int{2, 13, 14} {
		t.Run(fmt.Sprint(count), func(t *testing.T) {
			path, _ := deviceStack(t)
			data := "version: \"0.5\"\nname: lab\ndevices:\n"
			for i := 0; i < count; i++ {
				data += fmt.Sprintf("  simple%d: {build: ./simple}\n", i)
			}
			data += "vms:\n  host:\n    image: base\n    devices:\n"
			for i := 0; i < count; i++ {
				data += fmt.Sprintf("      binding%d: {source: simple%d, port: left}\n", i, i)
			}
			c, err := decode(path, []byte(data))
			if err == nil {
				err = c.Validate()
			}
			if count == 14 {
				want := "VM has too many native device attachments\n  VM: host\n  attachments: 14\n  maximum: 13\n  hint: split device attachments across VMs"
				if err == nil || err.Error() != want {
					t.Fatalf("error=%v; want %s", err, want)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := decode(path, encoded)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(c.Devices, decoded.Devices) || !reflect.DeepEqual(c.VMs["host"].Devices, decoded.VMs["host"].Devices) {
				t.Fatal("multiple declarations or bindings lost in normalized output")
			}
			vm := c.VMs["host"]
			vm.Devices["binding1"] = vm.Devices["binding0"]
			if err := c.Validate(); err == nil || err.Error() != `VM "host" and VM "host" both bind device port "simple0:left"` {
				t.Fatalf("duplicate port within one VM: %v", err)
			}
		})
	}
}

func deviceStack(t *testing.T) (string, []byte) {
	t.Helper()
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, "simple"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "simple", "device.json"), []byte(`{"abi":2,"name":"simple","ports":{"left":{"pci":{"vendor_id":4660,"device_id":4592,"class_id":2176,"revision":255},"bars":[4096]},"right":{"pci":{"vendor_id":4660,"device_id":4592,"class_id":2176,"revision":255},"bars":[4096]}}}`), 0600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(directory, "vm.yaml"), []byte(`version: "0.5"
name: lab
devices:
  simple0:
    build: ./simple
vms:
  host0:
    image: host-image
    devices:
      simple:
        source: simple0
        port: left
  bmc0:
    image: bmc-image
    devices:
      simple:
        source: simple0
        port: right
`)
}

func TestThreePortStackRoundTripAndOwnership(t *testing.T) {
	path, data := deviceStack(t)
	descriptor := `{"abi":2,"name":"simple","ports":{"left":{"pci":{"vendor_id":4660,"device_id":4592,"class_id":2176,"revision":255},"bars":[4096]},"right":{"pci":{"vendor_id":4660,"device_id":4592,"class_id":2176,"revision":255},"bars":[4096]},"server":{"pci":{"vendor_id":4660,"device_id":4592,"class_id":2176,"revision":255},"bars":[4096]}}}`
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "simple", "device.json"), []byte(descriptor), 0600); err != nil {
		t.Fatal(err)
	}
	data = append(data, []byte("      server:\n        source: simple0\n        port: server\n")...)
	c, err := decode(path, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	encoded, err := Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decode(path, encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.VMs, decoded.VMs) || len(decoded.VMs["bmc0"].Devices) != 2 {
		t.Fatal("three-port bindings changed in normalized output")
	}
	c.VMs["host0"].Devices["duplicate"] = VMDeviceConfig{Source: "simple0", Port: "server"}
	want := `VM "bmc0" and VM "host0" both bind device port "simple0:server"`
	if err := c.Validate(); err == nil || err.Error() != want {
		t.Fatalf("duplicate ownership: %v; want %s", err, want)
	}
}

func TestDeviceStackRoundTripAndResourceOrder(t *testing.T) {
	path, data := deviceStack(t)
	c, err := decode(path, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	if c.Devices["simple0"].Build != filepath.Join(filepath.Dir(path), "simple") {
		t.Fatal("relative build path not resolved")
	}
	order, err := c.ResourceOrder()
	if err != nil {
		t.Fatal(err)
	}
	want := []Resource{{Kind: "device", Name: "simple0"}, {Kind: "vm", Name: "bmc0"}, {Kind: "vm", Name: "host0"}}
	if !reflect.DeepEqual(order, want) {
		t.Fatalf("order=%v", order)
	}
	encoded, err := Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decode(path, encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.Devices, decoded.Devices) || !reflect.DeepEqual(c.VMs["host0"].Devices, decoded.VMs["host0"].Devices) {
		t.Fatal("bindings lost in normalized output")
	}
}

func TestInvalidDeviceBindings(t *testing.T) {
	path, data := deviceStack(t)
	cases := []struct{ name, old, new, want string }{
		{"version", `version: "0.5"`, `version: "0.4"`, "devices require stack format 0.5"},
		{"source", "source: simple0", "source: missing", "references unknown device"},
		{"port", "port: left", "port: absent", "references unknown port"},
		{"duplicate", "port: right", "port: left", "both bind device port"},
		{"unknown field", "port: left", "port: left\n        socket: wrong", "field socket not found"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			c, err := decode(path, []byte(strings.Replace(string(data), tt.old, tt.new, 1)))
			if err == nil {
				err = c.Validate()
			}
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error=%v; want %s", err, tt.want)
			}
		})
	}
}

func TestDeviceSharedMemoryBytesValidation(t *testing.T) {
	path, data := deviceStack(t)
	cases := []struct {
		name    string
		field   string
		wantErr string
	}{
		{"default omitted", "", ""},
		{"valid", "shared_memory_bytes: 8192", ""},
		{"not a multiple of 4096", "shared_memory_bytes: 5000", "shared_memory_bytes must be a multiple of 4096"},
		{"below minimum", "shared_memory_bytes: 4095", "shared_memory_bytes must be a multiple of 4096"},
		{"above maximum", fmt.Sprintf("shared_memory_bytes: %d", (64<<20)+4096), "shared_memory_bytes must be a multiple of 4096"},
		{"disabled alone", "disable_shared_memory: true", ""},
		{"disabled with a size", "disable_shared_memory: true\n    shared_memory_bytes: 8192", "cannot set both disable_shared_memory and shared_memory_bytes"},
	}
	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			modified := data
			if tt.field != "" {
				modified = []byte(strings.Replace(string(data), "build: ./simple", "build: ./simple\n    "+tt.field, 1))
			}
			c, err := decode(path, modified)
			if err == nil {
				err = c.Validate()
			}
			if tt.wantErr == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				return
			}
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("error=%v; want %s", err, tt.wantErr)
			}
		})
	}
}

func TestDeviceFieldsRequireVersionAndSource(t *testing.T) {
	path, _ := deviceStack(t)
	for _, data := range []string{
		"version: \"0.4\"\ndevices: {}\nvms: {node: {image: base}}\n",
		"version: \"0.4\"\nvms: {node: {image: base, devices: {}}}\n",
	} {
		if _, err := decode(path, []byte(data)); err == nil || !strings.Contains(err.Error(), "devices require stack format 0.5") {
			t.Fatalf("error=%v", err)
		}
	}
	_, err := decode(path, []byte("version: \"0.5\"\ndevices: {simple0: {}}\n"))
	want := `device "simple0" requires exactly one of build or image`
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v; want %s", err, want)
	}
}

func TestDeviceImageStackRoundTrip(t *testing.T) {
	for _, reference := range []string{"nvcr.io/acme/devices/simple:1.0.0", "nvcr.io/acme/devices/simple@sha256:" + strings.Repeat("a", 64)} {
		t.Run(reference, func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "vm.yaml")
			data := "version: \"0.5\"\nname: lab\ndevices:\n  simple0:\n    image: " + reference + "\nvms:\n  node:\n    image: base\n    devices:\n      simple: {source: simple0, port: left}\n"
			c, err := decode(path, []byte(data))
			if err != nil {
				t.Fatal(err)
			}
			if c.Devices["simple0"].Image != reference || c.Devices["simple0"].Build != "" {
				t.Fatal("image reference was treated as a local path")
			}
			encoded, err := Marshal(c)
			if err != nil {
				t.Fatal(err)
			}
			if strings.Contains(string(encoded), "build:") {
				t.Fatal("normalized image declaration contains build")
			}
			decoded, err := decode(path, encoded)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(c.Devices, decoded.Devices) || !reflect.DeepEqual(c.VMs["node"].Devices, decoded.VMs["node"].Devices) {
				t.Fatal("image declaration or attachment changed on round trip")
			}
		})
	}
}

func TestInvalidDeviceImageDeclarations(t *testing.T) {
	for _, tt := range []struct{ declaration, want string }{
		{`{build: ./simple, image: nvcr.io/acme/simple:1.0.0}`, `device "simple0" requires exactly one of build or image`},
		{`{build: " ", image: nvcr.io/acme/simple:1.0.0}`, `device "simple0" requires exactly one of build or image`},
		{`{image: " "}`, `device "simple0" requires exactly one of build or image`},
		{`{image: simple:1.0.0}`, `device "simple0" image: registry reference must include an explicit registry host`},
	} {
		_, err := decode(filepath.Join(t.TempDir(), "vm.yaml"), []byte("version: \"0.5\"\ndevices:\n  simple0: "+tt.declaration+"\n"))
		if err == nil || err.Error() != tt.want {
			t.Fatalf("%s: error=%v, want %s", tt.declaration, err, tt.want)
		}
	}
	for _, version := range []string{"0.1", "0.2", "0.3", "0.4"} {
		_, err := decode("vm.yaml", []byte("version: \""+version+"\"\ndevices: {simple0: {image: nvcr.io/acme/simple:1.0.0}}\n"))
		if err == nil || !strings.Contains(err.Error(), "devices require stack format 0.5") {
			t.Fatalf("format %s: %v", version, err)
		}
	}
}

func TestControllerLifecycleGrantsRoundTrip(t *testing.T) {
	path, data := deviceStack(t)
	data = []byte(strings.ReplaceAll(string(data), "port: left", "port: left\n        lifecycle: [observe]"))
	c, err := decode(path, data)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
	encoded, err := Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decode(path, encoded)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c.VMs, got.VMs) {
		t.Fatal("lifecycle grants lost")
	}
	for _, grants := range [][]string{{"restart"}, {"observe", "observe"}} {
		a := c.VMs["host0"].Devices["simple"]
		a.Lifecycle = grants
		c.VMs["host0"].Devices["simple"] = a
		err := c.Validate()
		want := "device lifecycle grants must be unique observe or ensure_on values\n  VM: host0\n  attachment: simple"
		if err == nil || err.Error() != want {
			t.Fatalf("error=%v", err)
		}
	}
}

func TestChipEndpointsDoNotConsumePCISlots(t *testing.T) {
	path, _ := deviceStack(t)
	manifest := `{"abi":2,"name":"simple","ports":{"left":{"pci":{"vendor_id":4660,"device_id":4592},"bars":[4096]},"right":{"chip":true}}}`
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "simple", "device.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	data := "version: \"0.5\"\nname: lab\ndevices:\n"
	for i := range 14 {
		data += fmt.Sprintf("  simple%d: {build: ./simple}\n", i)
	}
	data += "vms:\n  chips:\n    image: base\n    devices:\n"
	for i := range 14 {
		data += fmt.Sprintf("      power%d: {source: simple%d, port: right, lifecycle: [ensure_on]}\n", i, i)
	}
	c, err := decode(path, []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestChipPCIAddressSelection(t *testing.T) {
	path, _ := deviceStack(t)
	manifest := `{"abi":2,"name":"simple","ports":{"left":{"pci":{"vendor_id":4660,"device_id":4592},"bars":[4096]},"right":{"chip":true}}}`
	if err := os.WriteFile(filepath.Join(filepath.Dir(path), "simple", "device.json"), []byte(manifest), 0600); err != nil {
		t.Fatal(err)
	}
	data := "version: \"0.5\"\nname: lab\ndevices:\n"
	for i := range 14 {
		data += fmt.Sprintf("  simple%d: {build: ./simple}\n", i)
	}
	data += "vms:\n  chips:\n    image: base\n    devices:\n      nic: {source: simple0, port: left, pci_address: \"0000:03:00.0\"}\n"
	for i := range 14 {
		data += fmt.Sprintf("      power%d: {source: simple%d, port: right}\n", i, i)
	}
	c, err := decode(path, []byte(data))
	if err != nil {
		t.Fatal(err)
	}
	attachment := c.VMs["chips"].Devices["power0"]
	attachment.PCIAddress = "0000:02:00.0"
	c.VMs["chips"].Devices["power0"] = attachment
	err = c.Validate()
	want := "power-only device port cannot have a PCI address\n  VM: chips\n  attachment: power0\n  hint: omit pci_address from the power-only attachment"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v; want %s", err, want)
	}
}
