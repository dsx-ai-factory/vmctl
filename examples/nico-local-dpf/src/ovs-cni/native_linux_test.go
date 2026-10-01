// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeSFTranslation(t *testing.T) {
	for _, tc := range []struct {
		name, driver, port, parent string
		want                       bool
	}{
		{"native index differs from sfnum", "mlx5_core.sf", "pf0sf10", "0000:03:00.0", true},
		{"wrong sf", "mlx5_core.sf", "pf0sf2", "0000:03:00.0", false},
		{"wrong PCI function", "mlx5_core.sf", "pf0sf10", "0000:03:00.1", false},
		{"foreign driver", "virtio", "pf0sf10", "0000:03:00.0", false},
		{"VF", "mlx5_core.sf", "pf0vf10", "0000:03:00.0", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			mkdir := func(p string) {
				t.Helper()
				if err := os.MkdirAll(p, 0755); err != nil {
					t.Fatal(err)
				}
			}
			symlink := func(target, path string) {
				t.Helper()
				if err := os.Symlink(target, path); err != nil {
					t.Fatal(err)
				}
			}
			write := func(path, data string) {
				t.Helper()
				if err := os.WriteFile(path, []byte(data), 0644); err != nil {
					t.Fatal(err)
				}
			}
			parent := filepath.Join(root, "devices/0000:03:00.0")
			sf := filepath.Join(parent, "mlx5_core.sf.2")
			mkdir(sf)
			mkdir(filepath.Join(root, "bus/auxiliary/devices"))
			symlink(sf, filepath.Join(root, "bus/auxiliary/devices/mlx5_core.sf.2"))
			symlink("/drivers/"+tc.driver, filepath.Join(sf, "driver"))
			symlink("/drivers/mlx5_core", filepath.Join(parent, "driver"))
			write(filepath.Join(sf, "sfnum"), "10\n")
			link := filepath.Join(root, "class/net/en3f0pf0sf10")
			mkdir(link)
			repParent := filepath.Join(root, "devices", tc.parent)
			mkdir(repParent)
			symlink(repParent, filepath.Join(link, "device"))
			write(filepath.Join(link, "phys_port_name"), tc.port+"\n")
			input := []byte(`{"type":"ovs","deviceID":"mlx5_core.sf.2","interface_type":"dpdk","future":18446744073709551615}`)
			output, err := translate("ADD", "tenant0", input, func(id string) (bool, error) { return nativeSFDevice(root, id) })
			if err != nil {
				t.Fatal(err)
			}
			if got := strings.Contains(string(output), `"interface_type":"system"`); got != tc.want {
				t.Fatalf("system=%v want %v: %s", got, tc.want, output)
			}
			if !strings.Contains(string(output), "18446744073709551615") {
				t.Fatal("unknown field changed")
			}
		})
	}
}

// Old synthetic auxiliary entries have no native PCI/driver identity.
func TestSyntheticSFFallsThroughWithoutAdaptation(t *testing.T) {
	root := t.TempDir()
	device := filepath.Join(root, "bus/auxiliary/devices/mlx5_core.sf.26")
	if err := os.MkdirAll(device, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(device, "sfnum"), []byte("26\n"), 0644); err != nil {
		t.Fatal(err)
	}
	input := []byte(`{"type":"ovs","deviceID":"mlx5_core.sf.26","interface_type":"dpdk","mtu":1500}`)
	for _, command := range []string{"ADD", "CHECK", "DEL"} {
		output, err := translate(command, "p0_if", input, func(id string) (bool, error) { return nativeSFDevice(root, id) })
		if err != nil {
			t.Fatal(err)
		}
		if string(output) != string(input) {
			t.Fatalf("%s adapted synthetic SF: %s", command, output)
		}
	}
}
