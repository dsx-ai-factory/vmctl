// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package qemu

import (
	"strings"
	"testing"
)

func TestNativeDeviceOnARM64(t *testing.T) {
	for _, arch := range []string{"arm64", "aarch64", "host", ""} {
		t.Run(arch, func(t *testing.T) {
			r := StartRequest{Architecture: arch, CPUs: 1, MemoryMiB: 512, Devices: []NativeDevice{{Library: "/devices/simple.so", VendorID: 4660, DeviceID: 4592, BARSize: 4096}}}
			binary, args, err := commandForHost(r, Runtime{PIDFile: "/run/vm/arm/qemu.pid"}, "arm64")
			if err != nil {
				t.Fatal(err)
			}
			if binary != "qemu-system-aarch64" {
				t.Fatalf("emulator = %q", binary)
			}
			joined := strings.Join(args, " ")
			for _, want := range []string{"-machine virt", "pcie-root-port,id=vm-native-port", "bus=pcie.0,addr=0x12", "vmctl-pci,id=vm-native-device", "vendor-id=4660,device-id=4592,bar-size=4096"} {
				if !strings.Contains(joined, want) {
					t.Errorf("missing %q in %s", want, joined)
				}
			}
		})
	}
}

func TestNativeDevicePlatformAndAttachmentLimits(t *testing.T) {
	for _, tc := range []struct {
		isa, machine string
		count        int
		valid        bool
	}{
		{"x86_64", "q35", 1, true},
		{"aarch64", "virt", 1, true},
		{"aarch64", "virt,gic-version=3", 1, true},
		{"aarch64", "q35", 1, false},
		{"x86_64", "virt", 1, false},
		{"x86_64", "pc", 1, false},
		{"x86_64", "q35", 2, false},
		{"aarch64", "virt", 2, false},
	} {
		d := NativeDevice{Library: "/devices/simple.so", VendorID: 4660, DeviceID: 4592, BARSize: 4096}
		devices := []NativeDevice{d}
		if tc.count == 2 {
			devices = append(devices, d)
		}
		_, err := nativeDeviceArguments(StartRequest{Devices: devices}, Runtime{PIDFile: "/run/vm/one/qemu.pid"}, tc.isa, tc.machine)
		if tc.valid {
			if err != nil {
				t.Fatal(err)
			}
		} else if err == nil || err.Error() != "native PCI devices require at most one attachment per x86_64 q35 or aarch64 virt guest" {
			t.Fatalf("%+v: diagnostic = %v", tc, err)
		}
	}
}
