// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"slices"
	"strings"
	"testing"
)

func deviceArgumentIndex(t *testing.T, args []string, fragment string) int {
	t.Helper()
	index := slices.IndexFunc(args, func(argument string) bool { return strings.Contains(argument, fragment) })
	if index < 0 {
		t.Fatalf("missing %q in %s", fragment, strings.Join(args, " "))
	}
	return index
}

// Volumes used to precede the NICs. With a root disk and a config drive
// auto-placed at 0x1 and 0x2, the first volume took 0x3 and QEMU refused to
// start: "slot 3 function 0 not available for virtio-net-pci, in use by
// virtio-blk-pci". Volumes now follow every explicitly addressed device.
func TestVolumesFollowExplicitlyAddressedDevices(t *testing.T) {
	for _, arch := range []string{"x86_64", "aarch64"} {
		t.Run(arch, func(t *testing.T) {
			request := StartRequest{Name: "host", Architecture: arch, CPUs: 1, MemoryMiB: 512, VsockCID: 7,
				DiskPath: "/d.qcow2", ConfigDrivePath: "/c.img", AllowEgress: true,
				NICs: []NIC{{Tap: "tap0", MAC: "02:00:00:00:00:01"}},
				Volumes: []Volume{
					{ID: "data", Path: "/data.raw", Serial: "data"},
					{ID: "cfg", Path: "/cfg.raw", Serial: "cfg", ReadOnly: true},
				}}
			_, args, err := commandForHost(request, Runtime{}, "amd64")
			if err != nil {
				t.Fatal(err)
			}
			first := deviceArgumentIndex(t, args, "id=vm-volume-device-0,")
			for _, explicit := range []string{",netdev=l2", "vhost-vsock-pci,addr=0x5,", ",netdev=egress"} {
				if index := deviceArgumentIndex(t, args, explicit); index > first {
					t.Fatalf("volume device precedes %q: %s", explicit, strings.Join(args, " "))
				}
			}
			if deviceArgumentIndex(t, args, "id=vm-volume-device-1,") < first {
				t.Fatalf("volumes were reordered: %s", strings.Join(args, " "))
			}
		})
	}
}
