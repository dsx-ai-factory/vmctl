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
					{ID: "cfg", Path: "/cfg.raw", Serial: "cfg", ReadOnly: true, Media: true},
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

// Firmware connects only boot-order devices, so an inserted medium that is not
// the one-shot boot target is listed after the disk; data volumes are not.
func TestMediaListedAfterDiskAndDataVolumesUnlisted(t *testing.T) {
	request := StartRequest{Name: "host", Architecture: "aarch64", CPUs: 1, MemoryMiB: 512, DiskPath: "/d.qcow2",
		Volumes: []Volume{
			{ID: "os", Path: "/os.raw", Serial: "os", ReadOnly: true, Media: true},
			{ID: "data", Path: "/data.raw", Serial: "data"},
			{ID: "cfg", Path: "/cfg.raw", Serial: "cfg", ReadOnly: true, Media: true},
		}}
	_, args, err := commandForHost(request, Runtime{}, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	for _, want := range []string{"id=vm-root-device,drive=vm-root-disk,bootindex=1", "serial=os,bootindex=10", "serial=cfg,bootindex=12"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %q in %s", want, joined)
		}
	}
	if strings.Contains(joined, "serial=data,bootindex") {
		t.Fatalf("data volume is in the boot order: %s", joined)
	}

	request.BootOnceVolumeID = "os"
	_, args, err = commandForHost(request, Runtime{}, "amd64")
	if err != nil {
		t.Fatal(err)
	}
	joined = strings.Join(args, " ")
	if !strings.Contains(joined, "serial=os,bootindex=0") || !strings.Contains(joined, "serial=cfg,bootindex=12") || strings.Count(joined, "bootindex=0") != 1 {
		t.Fatalf("unexpected one-shot media boot order: %s", joined)
	}
}
