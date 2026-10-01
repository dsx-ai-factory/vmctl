// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/pkg/device"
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

func TestMultifunctionNativePlacement(t *testing.T) {
	r := StartRequest{Devices: multipleNativeDevices(2)}
	// Binding order must not determine PCI realization order.
	r.Devices[0].PCIAddress = "0000:01:00.1"
	r.Devices[1].PCIAddress = "0000:01:00.0"
	args, err := nativeDeviceArguments(r, Runtime{PIDFile: "/run/vm/test/qemu.pid"}, "aarch64", "virt")
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	pf0 := "vmctl-pci,id=vm-native-device-1,bus=vm-native-bus-1,addr=0,"
	pf1 := "vmctl-pci,id=vm-native-device,bus=vm-native-bus-1,addr=0.1,"
	if !strings.Contains(joined, pf0) || !strings.Contains(joined, pf1) || strings.Index(joined, pf0) > strings.Index(joined, pf1) {
		t.Fatalf("incorrect PF placement/order: %s", joined)
	}
	for _, arg := range args {
		if strings.HasPrefix(arg, "vmctl-pci,") && !strings.Contains(arg, ",multifunction=on") {
			t.Fatalf("missing multifunction: %s", arg)
		}
	}
}

func TestMultifunctionVFRanges(t *testing.T) {
	r := StartRequest{Devices: multipleNativeDevices(2)}
	for i := range r.Devices {
		r.Devices[i].PCIAddress = fmt.Sprintf("0000:01:00.%d", i)
		r.Devices[i].Interface = device.PCIInterface{PCI: device.PCIIdentity{VendorID: 1, DeviceID: 2}, BARs: []uint64{4096}, DMA: true, NoINTx: true, MSIXVectors: 4, SRIOV: &device.SRIOV{TotalVFs: 16, DeviceID: 3}}
	}
	args, err := nativeDeviceArguments(r, Runtime{PIDFile: "/run/vm/test/qemu.pid"}, "aarch64", "virt")
	if err != nil {
		t.Fatal(err)
	}
	// PF0 VFs use devfn 8..23; PF1 VFs use 24..39 (offset 23 from PF1).
	joined := strings.Join(args, " ")
	for _, want := range []string{",vf-offset=8", ",vf-offset=23"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("missing %s: %s", want, joined)
		}
	}
	r.Devices[0].Interface.SRIOV.TotalVFs = 248
	_, err = nativeDeviceArguments(r, Runtime{}, "aarch64", "virt")
	want := "native PCI VF address capacity is exhausted\n  PCI bus: 0000:01\n  hint: reduce total VF capacity on this bus to at most 248 or place PFs on separate buses"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v want %s", err, want)
	}
}
