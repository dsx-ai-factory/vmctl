// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package stack

import (
	"github.com/NVIDIA/vmctl/internal/domain"
	"github.com/NVIDIA/vmctl/internal/pciplan"
	"testing"
)

func TestStackLiveNICSupportsPinnedQ35(t *testing.T) {
	for _, tc := range []struct {
		name string
		want bool
	}{{"q35", true}, {"pc-q35-11.1", true}, {"pc-q35-10.2,usb=off", true}, {"virt-11.1", false}, {"pc", false}} {
		m := domain.Machine{Arch: "x86_64", MachineType: tc.name, State: domain.MachineRunning, Runtime: &domain.Runtime{NetworkTopologyVersion: pciplan.NetworkTopologyVersion, Hardware: &pciplan.Layout{}}}
		if got := stackMachineCanAttachLive(m); got != tc.want {
			t.Errorf("machine %s: got %v, want %v", tc.name, got, tc.want)
		}
	}
}
