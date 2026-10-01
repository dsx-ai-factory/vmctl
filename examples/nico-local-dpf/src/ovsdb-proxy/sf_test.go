// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSFProviderIdentityAndRename(t *testing.T) {
	for _, tc := range []struct {
		name, device, driver, port string
		owned                      bool
	}{
		{"en3f0pf0sf10", "0000:03:00.0", "mlx5_core", "pf0sf10", true},
		{"enp3s0f0s10", "0000:03:00.0", "mlx5_core", "pf0sf10", true},
		{"en3f0pf0sf10", "0000:04:00.0", "mlx5_core", "pf0sf10", false},
		{"en3f0pf0sf10", "0000:03:00.1", "mlx5_core", "pf0sf10", false},
		{"en3f0pf0sf10", "0000:03:00.0", "virtio_net", "pf0sf10", false},
		{"en3f0pf0sf10", "0000:03:00.0", "mlx5_core", "pf0vf10", false},
		{"en3f0pf0sf10", "0000:03:00.0", "mlx5_core", "pf1sf10", false},
		{"en3f0pf0sf10", "mlx5_core.sf.10", "mlx5_core.sf", "pf0sf10", false},
	} {
		t.Run(tc.name+"/"+tc.device+"/"+tc.driver+"/"+tc.port, func(t *testing.T) {
			root := t.TempDir()
			netroot := filepath.Join(root, "net")
			link := filepath.Join(netroot, tc.name)
			device := filepath.Join(root, "devices", tc.device)
			for _, dir := range []string{link, device} {
				if err := os.MkdirAll(dir, 0700); err != nil {
					t.Fatal(err)
				}
			}
			if err := os.Symlink(device, filepath.Join(link, "device")); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("/drivers/"+tc.driver, filepath.Join(device, "driver")); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(link, "phys_port_name"), []byte(tc.port+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			request := strings.ReplaceAll(insertVF, "pf0vf3", "en3f0pf0sf10")
			request = strings.Replace(request, `["map",[]]`, `["map",[["dpdk-devargs","0000:03:00.0,representor=sf10"]]]`, 1)
			got, err := rewrite([]byte(request), func(name string) (bool, error) { return modeledVFAt(netroot, name) })
			if err != nil {
				t.Fatal(err)
			}
			if !tc.owned {
				if string(got) != request {
					t.Fatalf("foreign SF was rewritten: %s", got)
				}
				return
			}
			if !bytes.Contains(got, []byte(`"type":"system"`)) || bytes.Contains(got, []byte("dpdk-devargs")) {
				t.Fatalf("SF did not select Linux provider: %s", got)
			}
			if !bytes.Contains(got, []byte(`"name":"en3f0pf0sf10"`)) {
				t.Fatalf("controller name changed: %s", got)
			}
		})
	}
}

func TestSFInvalidBusDiagnostic(t *testing.T) {
	_, err := nativeSF(t.TempDir(), "en999f0pf0sf10")
	want := "Cannot decode SF PCI bus\n  endpoint: en999f0pf0sf10\n  system error: strconv.ParseUint: parsing \"999\": value out of range"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %s", err, want)
	}
}
