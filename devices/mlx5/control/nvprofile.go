// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package control

import "encoding/binary"

const (
	NVBaseMACGUID    uint32 = 0x00000002
	NVBaseMACGUIDCap uint32 = 0x00000003
	NVInternalCPUCap uint32 = 0x0000000d
	NVPower          uint32 = 0x00000088
	NVPowerCap       uint32 = 0x00000089
	NVPFPCI          uint32 = 0x03000080
	NVLinkPort1      uint32 = 0x01010012
	NVLinkPort2      uint32 = 0x01020012
)

// NVSupport is the MNVQC read/write mask for the modeled TLVs. Class-3
// records retain their encoded host/function selector in the storage key.
func NVSupport(kind uint32) uint32 {
	switch kind {
	case NVHostPrivilege, NVInternalCPU, NVGlobalPCI, NVPower, NVLinkPort1, NVLinkPort2:
		return 3
	case NVGlobalPCICap, NVInternalCPUCap, NVPowerCap, NVBaseMACGUID, NVBaseMACGUIDCap:
		return 1
	}
	if kind == NVPFPCI || kind == NVPFPCI|1<<10 {
		return 3
	}
	return 0
}

func nvProfile(kind uint32) []byte {
	words := func(values ...uint32) []byte {
		out := make([]byte, len(values)*4)
		for i, value := range values {
			binary.BigEndian.PutUint32(out[i*4:], value)
		}
		return out
	}
	switch kind {
	case NVInternalCPUCap:
		return words(1<<30|1<<25, 0, 0, 0)
	case NVPowerCap:
		return words(2 | 1<<21)
	case NVPower:
		return words(1 << 20)
	case NVLinkPort1, NVLinkPort2:
		return words(2 << 2) // Ethernet only, two physical ports.
	case NVPFPCI, NVPFPCI | 1<<10:
		return words(10<<24|1<<23|63, 228, 0, 0)
	}
	return nil
}

func validNVProfile(kind uint32, data []byte) bool {
	w := func(offset int) uint32 { return binary.BigEndian.Uint32(data[offset:]) }
	switch kind {
	case NVPower:
		// Resources are allocated for the device's fixed two-port profile.
		return len(data) == 4 && w(0) == 1<<20
	case NVLinkPort1, NVLinkPort2:
		return len(data) == 4 && w(0) == 2<<2
	case NVPFPCI, NVPFPCI | 1<<10:
		// The hardware profile has 63 one-MiB SFs and 228 vectors. As on BlueField-3, next-boot configuration may
		// reserve fewer SFs (PF_TOTAL_SF below 63) within that capacity, but not more.
		return len(data) == 16 && w(0)&^0xffff == 10<<24|1<<23 && w(0)&0xffff <= 63 && w(4) == 228 && w(8) == 0 &&
			w(12) == 0
	}
	return false
}
