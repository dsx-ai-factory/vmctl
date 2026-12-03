// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package qemu

import (
	"context"
	"github.com/NVIDIA/vmctl/internal/acceleration"
	"math"
	"strings"
	"testing"
)

func TestPhysicalDeviceCommandAndMixedPlacement(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			r := StartRequest{Architecture: arch, CPUs: 2, MemoryMiB: 1024, PhysicalDevices: []PhysicalDevice{{HostPCIAddress: "0000:41:00.0", PCIAddress: "0000:03:00.0"}, {HostPCIAddress: "0000:41:00.1", PCIAddress: "0000:03:00.1"}}, Devices: multipleNativeDevices(1)}
			_, args, err := commandForHostKVM(r, Runtime{PIDFile: "/run/vm/test/qemu.pid"}, arch, true)
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(args, " ")
			for _, want := range []string{"vfio-pci,id=vm-physical-device-0,host=0000:41:00.0,bus=vm-pci-bus-3,addr=0x0.0,multifunction=on", "vfio-pci,id=vm-physical-device-1,host=0000:41:00.1,bus=vm-pci-bus-3,addr=0x0.1,multifunction=on", "vmctl-pci,id=vm-native-device,bus=vm-pci-bus-1,addr=0x0.0,"} {
				if !strings.Contains(joined, want) {
					t.Fatalf("missing %s: %s", want, joined)
				}
			}
			r.PhysicalDevices[1].PCIAddress = "0000:03:00.0"
			if _, _, err := commandForHostKVM(r, Runtime{}, arch, true); err == nil {
				t.Fatal("accepted duplicate guest address")
			}
		})
	}
}
func TestPhysicalDeviceRequiresKVM(t *testing.T) {
	r := StartRequest{Architecture: "amd64", PhysicalDevices: []PhysicalDevice{{HostPCIAddress: "0000:41:00.0"}}}
	want := "physical PCI devices require KVM acceleration\n  hint: use the host architecture and accelerator: kvm on a host with usable KVM"
	for _, tc := range []struct {
		host        string
		kvm         bool
		accelerator acceleration.Policy
	}{{"amd64", false, acceleration.Auto}, {"arm64", true, acceleration.Auto}, {"amd64", true, acceleration.TCG}} {
		r.Accelerator = tc.accelerator
		_, _, err := commandForHostKVM(r, Runtime{}, tc.host, tc.kvm)
		if err == nil || err.Error() != want {
			t.Fatalf("got %v; want %s", err, want)
		}
	}
	r.Accelerator = acceleration.KVM
	_, args, err := commandForHostKVM(r, Runtime{}, "amd64", true)
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "vfio-pci,id=vm-physical-device-0,host=0000:41:00.0,bus=vm-pci-bus-1,addr=0x0.0") || strings.Contains(joined, "vmctl-pci") {
		t.Fatal(joined)
	}
}

func TestPhysicalLayoutRetainsAssignmentsAcrossReorder(t *testing.T) {
	devices := []PhysicalDevice{{HostPCIAddress: "0000:41:00.0"}, {HostPCIAddress: "0000:61:00.0"}}
	initial, err := PlanHardware(StartRequest{Name: "node", Architecture: "amd64", PhysicalDevices: devices, Devices: multipleNativeDevices(1)})
	if err != nil {
		t.Fatal(err)
	}
	reordered, err := PlanHardware(StartRequest{Name: "node", Architecture: "amd64", Hardware: initial.Hardware, PhysicalDevices: []PhysicalDevice{devices[1], devices[0]}, Devices: multipleNativeDevices(1)})
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range devices {
		before, err := initial.Hardware.Lookup(physicalIdentity(d))
		if err != nil {
			t.Fatal(err)
		}
		after, err := reordered.Hardware.Lookup(physicalIdentity(d))
		if err != nil {
			t.Fatal(err)
		}
		if before != after {
			t.Fatalf("physical PCI assignment changed on reorder: before=%+v after=%+v", before, after)
		}
	}
}

func TestPhysicalFunctionBundleAutomaticCommand(t *testing.T) {
	for _, arch := range []string{"amd64", "arm64"} {
		t.Run(arch, func(t *testing.T) {
			r := StartRequest{Architecture: arch, PhysicalDevices: []PhysicalDevice{{HostPCIAddress: "0000:41:00.0", Group: "physical:gpu"}, {HostPCIAddress: "0000:41:00.1", Group: "physical:gpu"}}}
			_, args, err := commandForHostKVM(r, Runtime{}, arch, true)
			if err != nil {
				t.Fatal(err)
			}
			joined := strings.Join(args, " ")
			for _, want := range []string{"host=0000:41:00.0,bus=vm-pci-bus-1,addr=0x0.0,multifunction=on", "host=0000:41:00.1,bus=vm-pci-bus-1,addr=0x0.1,multifunction=on"} {
				if !strings.Contains(joined, want) {
					t.Fatalf("missing %s: %s", want, joined)
				}
			}
		})
	}
}

func TestLivePassthroughRejectsInsufficientMemlockBeforeRuntimeAccess(t *testing.T) {
	request := StartRequest{MemoryMiB: math.MaxInt, PhysicalDevices: []PhysicalDevice{{HostPCIAddress: "0000:41:00.0"}}}
	for _, operation := range []func(context.Context, StartRequest) (Runtime, error){NewLive(t.TempDir()).PlanStart, NewLive(t.TempDir()).Start} {
		_, err := operation(t.Context(), request)
		if err == nil || !strings.Contains(err.Error(), "locked-memory limit cannot cover passthrough guest RAM") {
			t.Fatalf("got %v", err)
		}
	}
}
