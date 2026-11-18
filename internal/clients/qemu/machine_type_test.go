// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: MIT
package qemu

import "testing"

func TestResolveMachineTypeAliasesAndOptions(t *testing.T) {
	listing := "Supported machines are:\nq35 Standard PC (alias of pc-q35-11.1)\npc-q35-11.1 Standard PC\nvirt Virtual machine (alias of virt-11.1)\nvirt-10.2 Virtual machine\n"
	for requested, want := range map[string]string{"q35": "pc-q35-11.1", "virt,virtualization=on": "virt-11.1,virtualization=on", "virt-10.2": "virt-10.2"} {
		got, err := resolveMachineType(requested, listing)
		if err != nil || got != want {
			t.Fatalf("%q => %q: %v", requested, got, err)
		}
	}
	_, err := resolveMachineType("pc-q35-99.0", listing)
	want := "QEMU machine type is unavailable\n  machine type: pc-q35-99.0\n  hint: choose a machine type supported by the selected QEMU runtime"
	if err == nil || err.Error() != want {
		t.Fatalf("error = %v", err)
	}
}
