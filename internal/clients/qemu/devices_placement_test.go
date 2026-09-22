// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func TestExplicitNativePlacementReservesBusesBeforeNICs(t *testing.T) {
	for _, arch := range []string{"x86_64", "aarch64"} {
		t.Run(arch, func(t *testing.T) {
			r := StartRequest{Architecture: arch, CPUs: 1, MemoryMiB: 512, Devices: multipleNativeDevices(4), AllowEgress: true, MaxNICSlots: 16}
			r.Devices[1].PCIAddress = "0000:03:00.0"
			_, args, err := commandForHost(r, Runtime{PIDFile: "/run/vm/test/qemu.pid"}, arch)
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(args, " ")
			for i, bus := range []int{1, 3, 2, 4} {
				suffix := ""
				if i != 0 {
					suffix = fmt.Sprintf("-%d", i)
				}
				want := fmt.Sprintf("vmctl-pci,id=vm-native-device%s,bus=vm-native-bus-%d,addr=0,", suffix, bus)
				if !strings.Contains(joined, want) {
					t.Fatalf("missing %s in %s", want, joined)
				}
			}
			for bus := 1; bus <= 13; bus++ {
				want := fmt.Sprintf("pcie-root-port,id=vm-native-bus-%d,chassis=%d,slot=%d,bus=pcie.0,addr=0x%x.%d,multifunction=on", bus, 32+bus, 17+bus, 0x10+(bus-1)/8, (bus-1)%8)
				if !slices.Contains(args, want) {
					t.Fatalf("missing reserved bus %d: %s", bus, joined)
				}
			}
			if arch == "x86_64" {
				for slot := 0; slot < 16; slot++ {
					want := fmt.Sprintf("pcie-root-port,id=nic-slot-%d,chassis=%d,slot=%d,addr=0x%x.%d", slot, slot+1, slot+1, 0x12+slot/8, slot%8)
					if !strings.Contains(joined, want) {
						t.Fatalf("missing relocated NIC port %s", want)
					}
				}
			}
		})
	}
}

func TestExplicitNativePlacementRejectsNetworkConflict(t *testing.T) {
	r := StartRequest{Architecture: "aarch64", Devices: multipleNativeDevices(1), NICs: make([]NIC, 12), AllowEgress: true}
	r.Devices[0].PCIAddress = "0000:03:00.0"
	_, err := nativeDeviceArguments(r, Runtime{}, "aarch64", "virt")
	want := "native PCI placement conflicts with a network device\n  root PCI slot: 0x11\n  hint: reduce directly attached NICs or omit pci_address"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v want %s", err, want)
	}
	r.AllowEgress = false
	r.NICs[11].Tap = "tap11"
	_, err = nativeDeviceArguments(r, Runtime{}, "aarch64", "virt")
	want = strings.ReplaceAll(want, "0x11", "0x10")
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v want %s", err, want)
	}
	r.NICs = nil
	r.MaxNICSlots = 17
	_, err = nativeDeviceArguments(r, Runtime{}, "aarch64", "virt")
	want = "native PCI placement has too many network slots\n  network slots: 17\n  hint: use at most 16 network slots"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v want %s", err, want)
	}
}
