// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestFlavorNVProfilesRoundTripAndRejectUnavailableModes(t *testing.T) {
	store, _ := openTestStore(t, ZeroTrust)
	for _, kind := range []uint32{NVInternalCPUCap, NVPowerCap, NVPower, NVLinkPort1, NVLinkPort2, NVPFPCI, NVPFPCI | 1<<10} {
		factory, status, err := store.NVConfig(t.Context(), DPU, kind, false, true, make([]byte, 256))
		if err != nil || status != 0 {
			t.Fatalf("read %x: %d %v", kind, status, err)
		}
		_, status, err = store.NVConfig(t.Context(), DPU, kind, true, false, factory)
		expected := byte(0)
		if NVSupport(kind)&2 == 0 {
			expected = NVWriteDenied
		}
		if err != nil || status != expected {
			t.Fatalf("write %x: %d %v", kind, status, err)
		}
		next, status, err := store.NVConfig(t.Context(), DPU, kind, false, false, make([]byte, 256))
		if err != nil || status != 0 || !bytes.Equal(next, factory) {
			t.Fatalf("roundtrip %x: %x %d %v", kind, next, status, err)
		}
	}
	for _, kind := range []uint32{NVPower, NVLinkPort1, NVPFPCI} {
		data := nvProfile(kind)
		binary.BigEndian.PutUint32(data, ^uint32(0))
		if _, status, err := store.NVConfig(t.Context(), DPU, kind, true, false, data); err != nil || status != 7 {
			t.Fatalf("unmodeled value %x: %d %v", kind, status, err)
		}
	}
	if NVSupport(NVLinkPort2+1<<16) != 0 || NVSupport(NVPFPCI+2<<10) != 0 {
		t.Fatal("advertised absent port/function")
	}
}

func TestFlavorGlobalPCIRequest(t *testing.T) {
	store, _ := openTestStore(t, ZeroTrust)
	data := make([]byte, 12)
	binary.BigEndian.PutUint32(data, 1<<31|1<<28|1<<20|1<<19)
	binary.BigEndian.PutUint32(data[4:], 1<<31|1<<28|1<<16|16)
	if _, status, err := store.NVConfig(t.Context(), DPU, NVGlobalPCI, true, false, data); err != nil || status != 0 {
		t.Fatalf("flavor PCI write: %d %v", status, err)
	}
	config, err := store.Configuration(t.Context())
	if err != nil || !config.Saved.SRIOV || config.Saved.VFs != 16 {
		t.Fatalf("saved VF allocation: %+v %v", config, err)
	}
}

func TestFlavorPFPCIReservesFewerSFs(t *testing.T) {
	store, _ := openTestStore(t, ZeroTrust)
	for total, want := range map[uint32]byte{30: 0, 63: 0, 64: 7} {
		data := nvProfile(NVPFPCI)
		binary.BigEndian.PutUint32(data, 10<<24|1<<23|total)
		if _, status, err := store.NVConfig(t.Context(), DPU, NVPFPCI, true, false, data); err != nil || status != want {
			t.Fatalf("PF_TOTAL_SF=%d: status %d %v, want %d", total, status, err, want)
		}
	}
}
