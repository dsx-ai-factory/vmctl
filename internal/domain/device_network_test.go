// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package domain

import "testing"

func TestNativeUplinkDoesNotConsumeGuestNICSlot(t *testing.T) {
	m := Machine{MaxNICSlots: 1, NICs: []MachineNIC{{NetworkID: "fabric", NativeDevice: "nic"}, {NetworkID: "admin"}}, Runtime: &Runtime{NICs: []RuntimeNIC{{NetworkID: "fabric"}, {NetworkID: "admin"}}}}
	NormalizeMachineNICs(&m)
	if m.MaxNICSlots != 1 || GuestNICCount(m.NICs) != 1 || m.NICs[0].Slot < MaximumMaxNICSlots || m.NICs[1].Slot != 0 {
		t.Fatalf("NIC placement: %+v", m.NICs)
	}
	if m.Runtime.NICs[0].DeviceID != "" || m.Runtime.NICs[0].NetdevID != "" || m.Runtime.NICs[1].DeviceID == "" {
		t.Fatalf("runtime invented a guest uplink NIC: %+v", m.Runtime.NICs)
	}
}
