// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package stack

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func deviceStack(t *testing.T) (string, []byte) {
	t.Helper()
	directory := t.TempDir()
	if err := os.Mkdir(filepath.Join(directory, "simple"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "simple", "device.json"), []byte(`{"abi":1,"name":"simple","ports":["left","right"],"vendor_id":4660,"device_id":4592,"bar_size":4096}`), 0600); err != nil {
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

func TestDeviceFieldsRequireVersionAndBuild(t *testing.T) {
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
	want := `device "simple0" requires a local name and build directory`
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v; want %s", err, want)
	}
}
