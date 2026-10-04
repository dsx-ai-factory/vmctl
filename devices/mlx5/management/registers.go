// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package management

import (
	"context"
	"encoding/binary"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
)

// Handle executes a validated client request at the server's authority. Caller
// role must come from the server BAR, never from client-controlled payload.
func Handle(ctx context.Context, store *control.Store, role control.Role, request Frame) (Frame, error) {
	response := request
	response.SetReply()
	reg, method, data, valid := RegisterRequest(response[24:])
	status := byte(7)
	if valid && (role == control.Host || role == control.DPU) {
		var err error
		status, err = access(ctx, store, role, reg, method == 2, data)
		if err != nil {
			return Frame{}, err
		}
	}
	response[24+2] = status
	response[24+6] |= 0x80
	return response, nil
}

func access(ctx context.Context, store *control.Store, role control.Role, reg uint16, write bool, data []byte) (byte, error) {
	// GET methods never write NV state. Unsupported registers/methods are
	// explicit protocol errors, not successful zero-filled responses.
	switch reg {
	case 0x907f, 0x9060, 0x9061, 0x9062, 0x9063, 0x9064:
		return componentRegister(role, reg, write, data), nil
	case 0x9033: // MNVIA: invalidate all saved configuration, SET only.
		if !write {
			return 6, nil
		}
		// Target 0 is ALL; bits 4..8 identify the writer. Other fields
		// are reserved (mstflint reg_access_hca_mnvia_reg_ext).
		if len(data) != 8 || binary.BigEndian.Uint32(data)&^uint32(0x1f0) != 0 || binary.BigEndian.Uint32(data[4:]) != 0 {
			return 7, nil
		}
		return store.ResetNVConfig(ctx, role)
	case 0x9034: // MNVGC
		if write {
			return 6, nil
		}
		if len(data) != 16 {
			return 7, nil
		}
		clear(data)
		value := uint32(1) // factory settings; current-setting reads not advertised
		if role == control.DPU {
			value |= 4
		}
		binary.BigEndian.PutUint32(data, value)
	case 0x904a: // MMHI
		if write {
			return 6, nil
		}
		if len(data) != 128 {
			return 7, nil
		}
		clear(data)
		if role == control.DPU {
			binary.BigEndian.PutUint32(data[4:], 1)
		}
		binary.BigEndian.PutUint32(data[8:], 3)
	case 0x9020: // MGIR
		if write {
			return 6, nil
		}
		if len(data) != 160 {
			return 7, nil
		}
		configuration, err := store.Configuration(ctx)
		if err != nil {
			return 0, err
		}
		clear(data)
		binary.BigEndian.PutUint32(data, 0x214)
		binary.BigEndian.PutUint32(data[4:], 2<<16) // MGIR num_ports: both physical uplinks.
		binary.BigEndian.PutUint32(data[8:], 0x214)
		// MGIR manufacturing_base_mac occupies bytes 18 through 23.
		mac := configuration.MAC(0)
		copy(data[18:24], mac[:])
		copy(data[48:64], "VMCTL_SOFTWARE")
	case 0x9030: // MNVQC
		if write {
			return 6, nil
		}
		if len(data) != 8 {
			return 7, nil
		}
		kind := binary.BigEndian.Uint32(data)
		binary.BigEndian.PutUint32(data[4:], control.NVSupport(kind))
	case 0x9024: // MNVDA
		if len(data) < 12 {
			return 7, nil
		}
		header := binary.BigEndian.Uint32(data)
		length := int(header & 0x1ff)
		kind := binary.BigEndian.Uint32(data[4:])
		if length == 0 || length%4 != 0 || length > 256 || 12+length > len(data) {
			return 7, nil
		}
		// Only our single external host is addressable. The DPU has no
		// second, independent host privilege TLV.
		if kind>>24 == 7 && kind&0x00fc0000 != 0 {
			return 7, nil
		}
		mode := (header >> 22) & 3
		// MNVDA access modes are NEXT=0, CURRENT=1, FACTORY=2.
		// MFT also reads CURRENT internal-CPU configuration after set_raw,
		// even when MNVGC does not advertise general current-setting reads.
		currentCPU := mode == 1 && kind == control.NVInternalCPU
		if mode != 0 && mode != 2 && !currentCPU || write && mode != 0 {
			return 7, nil
		}
		// The modeled CPU remains embedded; pending NV writes do not change
		// that active profile. Its current value equals the factory profile.
		out, status, err := store.NVConfig(ctx, role, kind, write, mode == 2 || currentCPU, data[12:12+length])
		if err != nil || status != 0 {
			return status, err
		}
		// MFT normally supplies a 256-byte GET buffer. Return the stored
		// TLV's actual length while preserving the caller's header fields.
		binary.BigEndian.PutUint32(data, header&^0x1ff|uint32(len(out)&0x1ff))
		clear(data[12:])
		copy(data[12:], out)
	default:
		return 4, nil
	}
	return 0, nil
}
