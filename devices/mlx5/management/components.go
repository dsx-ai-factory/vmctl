// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package management

import (
	"encoding/binary"
	"math"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
)

// componentRegister implements the read-only firmware inventory used by flint.
// Wire layouts follow Mellanox/mstflint tools_layouts/reg_access_hca_layouts.
// The sole boot component is the software model, not a flashable NVIDIA image.
func componentRegister(role control.Role, reg uint16, write bool, data []byte) byte {
	if write {
		return 6
	}
	switch reg {
	case 0x907f: // MCAM: register availability, not permission to burn firmware.
		if len(data) != 72 {
			return 7
		}
		group, features := data[3], data[1]
		clear(data)
		data[3], data[1] = group, features
		if group == 0 {
			// Flint requires all five component registers to select firmware control.
			// MCC reports idle; MCDA rejects data access. No DMA support is advertised.
			binary.BigEndian.PutUint32(data[8:], 0x1f)
			binary.BigEndian.PutUint32(data[16:], 1) // MGIR
		}
	case 0x9060: // MCQS: one active boot component at index zero.
		if len(data) != 16 || binary.BigEndian.Uint32(data)&0x0fffffff != 0 || data[15] != 0 {
			return 7
		}
		clear(data)
		binary.BigEndian.PutUint32(data, 1<<31)    // last index
		binary.BigEndian.PutUint16(data[6:], 1)    // BOOT_IMG
		binary.BigEndian.PutUint32(data[8:], 0x23) // IN_USE / ACTIVE
	case 0x9061: // MCQI: capabilities and version, with bounded partial reads.
		if len(data) < 24 || binary.BigEndian.Uint32(data)&0x7fffffff != 0 || binary.BigEndian.Uint32(data[4:]) != 0 {
			return 7
		}
		var info [124]byte
		switch data[11] {
		case 0:
			binary.BigEndian.PutUint32(info[:], 3) // capabilities and version only
			// No image bytes, read enable, write size, or update capacity.
		case 1:
			// Software-model release, not a released NVIDIA firmware version.
			// Vendor Flint omits numeric version/date when these are zero;
			// NICo requires both fields during hardware enumeration.
			info[0] = 0x20                                    // build_time_valid
			info[3] = 15                                      // Includes the terminating NUL.
			binary.BigEndian.PutUint32(info[4:], 0x01000000)  // 1.0.0
			binary.BigEndian.PutUint32(info[12:], 0x20261003) // BCD 2026-10-03
			copy(info[32:], "VMCTL_SOFTWARE")
		default:
			return 7
		}
		offset := uint64(binary.BigEndian.Uint32(data[16:]))
		size := uint64(binary.BigEndian.Uint16(data[22:]))
		// MFT 4.34 requests 128 bytes in the 124-byte MCQI data union.
		// Bound the actual response by info_size and the supplied buffer.
		if offset > uint64(len(info)) || size > 128 {
			return 7
		}
		size = min(size, uint64(len(info))-offset)
		if size > uint64(len(data))-24 {
			return 7
		}
		clear(data[24:])
		binary.BigEndian.PutUint32(data[12:], uint32(len(info)))
		copy(data[24:24+size], info[offset:])
	case 0x9062: // MCC: idle, no update handle can be acquired.
		if len(data) != 32 || binary.BigEndian.Uint16(data[6:]) != 0 || binary.BigEndian.Uint32(data[20:]) != 0 {
			return 7
		}
		clear(data)
	case 0x9063: // MCDA: there is no downloadable or uploadable flash image.
		return 6
	case 0x9064: // MQIS: chunked software identity strings.
		if len(data) < 16 {
			return 7
		}
		var value string
		switch data[3] {
		case 1:
			value = "VMCTL_SOFTWARE"
		case 2:
			value = "vmctl modeled mlx5 device"
			// NICo discovers DPUs from the vendor Flint description.
			if role == control.DPU {
				value = "vmctl modeled BlueField-3 DPU"
			}
		case 3, 4:
			value = "VMCTL_SOFTWARE"
		default:
			return 7
		}
		value += "\x00"
		valueLength := len(value)
		if valueLength > math.MaxUint16 {
			return 7
		}
		length := uint16(valueLength)
		offset := binary.BigEndian.Uint16(data[8:])
		size := binary.BigEndian.Uint16(data[10:])
		if offset > length || int(size) > len(data)-16 {
			return 7
		}
		size = min(size, length-offset)
		binary.BigEndian.PutUint16(data[6:], length)
		binary.BigEndian.PutUint16(data[10:], size)
		clear(data[16:])
		copy(data[16:], value[offset:offset+size])
	}
	return 0
}
