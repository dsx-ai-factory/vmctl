// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT

package qemu

import (
	"slices"
	"strings"
	"testing"

	"github.com/NVIDIA/vmctl/internal/domain"
)

func TestIPMIAttachesSimulatedBMCThroughPlannedPCIKCS(t *testing.T) {
	for _, arch := range []string{"aarch64", "x86_64"} {
		request := StartRequest{Name: "host", Architecture: arch, CPUs: 1, MemoryMiB: 512, DiskPath: "/disk.qcow2", IPMI: true}
		planned, err := planHardwareForHost(request, arch)
		if err != nil {
			t.Fatal(err)
		}
		assignment, err := planned.Hardware.Lookup("ipmi")
		if err != nil {
			t.Fatalf("%s: IPMI interface has no planned PCI position: %v", arch, err)
		}
		_, args, err := commandForHostKVM(planned, Runtime{}, arch, true)
		if err != nil {
			t.Fatal(err)
		}
		kcs := slices.Index(args, "pci-ipmi-kcs,id=vm-ipmi-kcs,bmc=vm-ipmi-bmc"+pciArguments(planned.Hardware)["ipmi"])
		bmc := slices.Index(args, "ipmi-bmc-sim,id=vm-ipmi-bmc")
		if bmc < 1 || kcs < 1 || args[bmc-1] != "-device" || args[kcs-1] != "-device" || bmc > kcs {
			t.Fatalf("%s: IPMI devices missing or out of order at %v: %v", arch, assignment.Address, args)
		}
		assertNoPCICollisions(t, args)
	}
}

func TestNoIPMIUnlessRequested(t *testing.T) {
	request := StartRequest{Name: "host", Architecture: "aarch64", CPUs: 1, MemoryMiB: 512}
	_, args, err := commandForHostKVM(request, Runtime{}, "aarch64", true)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(strings.Join(args, " "), "ipmi") {
		t.Fatalf("IPMI enabled without a request: %v", args)
	}
}

func TestBlueFieldBoardRejectsIPMI(t *testing.T) {
	r := StartRequest{BoardType: domain.BlueFieldBMCBoard, Name: "bmc", MachineType: domain.BlueFieldBMCMachine, Firmware: "boot", DiskPath: "flash", IPMI: true}
	_, _, err := blueFieldBMCCommand(r, Runtime{})
	want := "invalid BlueField BMC launch configuration\n  machine: bmc\n  problem: IPMI attachment is unsupported"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v, want %q", err, want)
	}
}
