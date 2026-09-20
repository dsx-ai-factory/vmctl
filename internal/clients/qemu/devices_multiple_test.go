// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/nvidia-dev/vmctl/pkg/device"
)

func multipleNativeDevices(count int) []NativeDevice {
	devices := make([]NativeDevice, count)
	for i := range devices {
		devices[i] = NativeDevice{Library: fmt.Sprintf("/devices/%d.so", i), Interface: device.PCIInterface{PCI: device.PCIIdentity{VendorID: 4660, DeviceID: 4592, ClassID: 2176, Revision: 255}, BARs: []uint64{4096}}}
		devices[i].Configuration.Port = fmt.Sprintf("port-%d", i)
	}
	return devices
}

func TestMultipleNativeDevicePlacement(t *testing.T) {
	for _, arch := range []string{"x86_64", "aarch64"} {
		t.Run(arch, func(t *testing.T) {
			r := StartRequest{Architecture: arch, CPUs: 1, MemoryMiB: 512, Devices: multipleNativeDevices(2), MaxNICSlots: 16, GuestAgent: true, VsockCID: 10, AllowEgress: true}
			runtime := Runtime{PIDFile: "/run/vm/one/qemu.pid", GuestAgentPath: "/run/vm/one/qga"}
			_, args, err := commandForHost(r, runtime, arch)
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(args, " ")
			for _, want := range []string{
				"pcie-root-port,id=vm-native-port,chassis=33,slot=18,bus=pcie.0,addr=0x12",
				"vmctl-pci,id=vm-native-device,bus=vm-native-port,addr=0,library=/devices/0.so,config=/run/vm/one/device-0.json",
				"pcie-root-port,id=vm-native-port-1,chassis=34,slot=19,bus=pcie.0,addr=0x13",
				"vmctl-pci,id=vm-native-device-1,bus=vm-native-port-1,addr=0,library=/devices/1.so,config=/run/vm/one/device-1.json",
			} {
				if strings.Count(joined, want) != 1 {
					t.Errorf("expected one %q in %s", want, joined)
				}
			}
			_, again, err := commandForHost(r, runtime, arch)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(args, again) {
				t.Fatal("unchanged configuration has different placement")
			}
		})
	}
}

func TestNativeDevicePlacementAvoidsNICs(t *testing.T) {
	for _, tc := range []struct {
		name, arch, model string
		nics, count       int
		egress            bool
		want              []int
	}{
		{"full native window", "x86_64", "", 0, 13, false, []int{18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30}},
		{"hotplug NICs and egress", "x86_64", "", 16, 12, true, []int{18, 19, 20, 22, 23, 24, 25, 26, 27, 28, 29, 30}},
		{"ARM direct NICs", "aarch64", "", 16, 9, true, []int{22, 23, 24, 25, 26, 27, 28, 29, 30}},
		{"x86 direct NICs", "x86_64", "e1000", 16, 9, true, []int{22, 23, 24, 25, 26, 27, 28, 29, 30}},
		{"absent tap does not occupy slot", "aarch64", "", 16, 13, false, []int{18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := StartRequest{Architecture: tc.arch, CPUs: 1, MemoryMiB: 512, NICModel: tc.model, MaxNICSlots: 16, NICs: make([]NIC, tc.nics), AllowEgress: tc.egress, Devices: multipleNativeDevices(tc.count)}
			if tc.egress {
				for i := range r.NICs {
					r.NICs[i] = NIC{Tap: fmt.Sprintf("tap%d", i), Slot: i}
				}
			}
			board := "q35"
			if tc.arch == "aarch64" {
				board = "virt"
			}
			args, err := nativeDeviceArguments(r, Runtime{PIDFile: "/run/vm/one/qemu.pid"}, tc.arch, board)
			if err != nil {
				t.Fatal(err)
			}
			if len(args) != 4*len(tc.want) {
				t.Fatalf("arguments = %v", args)
			}
			for i, slot := range tc.want {
				if !strings.HasSuffix(args[4*i+1], fmt.Sprintf(",addr=0x%x", slot)) {
					t.Fatalf("root port %d: %s", i, args[4*i+1])
				}
			}
			_, command, err := commandForHost(r, Runtime{PIDFile: "/run/vm/one/qemu.pid"}, tc.arch)
			if err != nil {
				t.Fatal(err)
			}
			addresses := make(map[string]string)
			for i, arg := range command {
				if arg != "-device" {
					continue
				}
				device := command[i+1]
				var bus, address string
				for _, option := range strings.Split(device, ",") {
					if value, ok := strings.CutPrefix(option, "bus="); ok {
						bus = value
					}
					if value, ok := strings.CutPrefix(option, "addr="); ok {
						address = value
					}
				}
				if address == "" || (bus != "" && bus != "pcie.0") {
					continue
				}
				// PCI function zero can be written either with or without .0.
				address = strings.TrimSuffix(address, ".0")
				if previous, exists := addresses[address]; exists {
					t.Fatalf("PCI address %s is shared by %s and %s", address, previous, device)
				}
				addresses[address] = device
			}
			r.Devices = multipleNativeDevices(len(tc.want) + 1)
			_, err = nativeDeviceArguments(r, Runtime{}, tc.arch, board)
			want := fmt.Sprintf("native PCI device capacity is exhausted\n  requested attachments: %d\n  available slots: %d\n  PCI slot range: 0x12 through 0x1e\n  hint: reduce native device attachments or directly attached NICs", len(tc.want)+1, len(tc.want))
			if err == nil || err.Error() != want {
				t.Fatalf("diagnostic = %v; want %s", err, want)
			}
		})
	}
}
