// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package domain

import "testing"

func TestNativeUplinkDoesNotConsumeGuestNICSlot(t *testing.T) {
	m := Machine{MaxNICSlots: 1, NICs: []MachineNIC{{NetworkID: "fabric", NativeDevice: "nic"}, {NetworkID: "admin"}}, Runtime: &Runtime{NICs: []RuntimeNIC{{NetworkID: "fabric"}, {NetworkID: "admin"}}}}
	NormalizeMachineNICs(&m)
	if m.MaxNICSlots != 1 || GuestNICCount(m.NICs) != 1 || m.NICs[0].Slot != 16 || m.NICs[1].Slot != 0 {
		t.Fatalf("NIC placement: %+v", m.NICs)
	}
	if m.Runtime.NICs[0].DeviceID != "" || m.Runtime.NICs[0].NetdevID != "" || m.Runtime.NICs[1].DeviceID == "" {
		t.Fatalf("runtime invented a guest uplink NIC: %+v", m.Runtime.NICs)
	}
}

func TestNativeSlotNamespacePreservesExistingCapacity(t *testing.T) {
	for _, capacity := range []int{8, 16, 33} {
		m := Machine{MaxNICSlots: capacity, NICs: []MachineNIC{{NetworkID: "native", NativeDevice: "mlx5"}}}
		NormalizeMachineNICs(&m)
		want := 16
		if capacity > 16 {
			want = capacity
		}
		if m.NICs[0].Slot != want {
			t.Fatalf("capacity %d: native slot %d, want %d", capacity, m.NICs[0].Slot, want)
		}
		NormalizeMachineNICs(&m)
		if m.NICs[0].Slot != want {
			t.Fatal("existing attachment was renumbered")
		}
	}
}
