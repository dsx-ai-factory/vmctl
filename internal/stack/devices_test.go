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
	if err := os.Mkdir(filepath.Join(directory, "rshim"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, "rshim", "device.json"), []byte(`{"abi":1,"name":"rshim","ports":["host","bmc"],"vendor_id":5555,"device_id":49875,"bar_size":1048576}`), 0600); err != nil {
		t.Fatal(err)
	}
	return filepath.Join(directory, "vm.yaml"), []byte(`version: "0.5"
name: lab
devices:
  rshim0:
    build: ./rshim
vms:
  host0:
    image: host-image
    devices:
      rshim:
        source: rshim0
        port: host
  bmc0:
    image: bmc-image
    devices:
      rshim:
        source: rshim0
        port: bmc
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
	if c.Devices["rshim0"].Build != filepath.Join(filepath.Dir(path), "rshim") {
		t.Fatal("relative build path not resolved")
	}
	order, err := c.ResourceOrder()
	if err != nil {
		t.Fatal(err)
	}
	want := []Resource{{Kind: "device", Name: "rshim0"}, {Kind: "vm", Name: "bmc0"}, {Kind: "vm", Name: "host0"}}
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
		{"source", "source: rshim0", "source: missing", "references unknown device"},
		{"port", "port: host", "port: absent", "references unknown port"},
		{"duplicate", "port: bmc", "port: host", "both bind device port"},
		{"unknown field", "port: host", "port: host\n        socket: wrong", "field socket not found"},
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
	_, err := decode(path, []byte("version: \"0.5\"\ndevices: {rshim0: {}}\n"))
	want := `device "rshim0" requires a local name and build directory`
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v; want %s", err, want)
	}
}
