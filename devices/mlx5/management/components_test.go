// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package management

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/nvidia-dev/vmctl/devices/mlx5/control"
)

func TestFlintComponentDiscovery(t *testing.T) {
	for _, role := range []control.Role{control.Host, control.DPU} {
		query := func(reg uint16, data []byte) []byte {
			t.Helper()
			status, err := access(t.Context(), nil, role, reg, false, data)
			if err != nil || status != 0 {
				t.Fatalf("register %04x: status=%d error=%v", reg, status, err)
			}
			return data
		}
		caps := query(0x907f, make([]byte, 72))
		if binary.BigEndian.Uint32(caps[8:])&31 != 31 || binary.BigEndian.Uint32(caps[16:])&1 == 0 {
			t.Fatalf("missing flint discovery registers: %x", caps)
		}
		if binary.BigEndian.Uint32(caps[12:])&(1<<28) != 0 {
			t.Fatal("DMA advertised")
		}
		status := query(0x9060, make([]byte, 16))
		if binary.BigEndian.Uint32(status) != 1<<31 || binary.BigEndian.Uint16(status[6:]) != 1 || binary.BigEndian.Uint32(status[8:]) != 0x23 {
			t.Fatalf("boot component: %x", status)
		}
		info := make([]byte, 148)
		info[0] = 0x80 // Exact pending-component selector used by vendor Flint.
		binary.BigEndian.PutUint16(info[22:], 128)
		query(0x9061, info)
		if binary.BigEndian.Uint32(info[24:]) != 3 || !bytes.Equal(info[28:], make([]byte, 120)) {
			t.Fatalf("read-only capabilities: %x", info)
		}
		info[0] = 0 // Running version query.
		info[11] = 1
		query(0x9061, info)
		if binary.BigEndian.Uint32(info[12:]) != 124 || string(bytes.TrimRight(info[56:], "\x00")) != "VMCTL_SOFTWARE" {
			t.Fatalf("version: %x", info)
		}
		// A partial version read must return the same bytes at the requested offset.
		want := append([]byte(nil), info[56:64]...)
		binary.BigEndian.PutUint32(info[16:], 32)
		binary.BigEndian.PutUint16(info[22:], 8)
		query(0x9061, info)
		if !bytes.Equal(info[24:32], want) || !bytes.Equal(info[32:], make([]byte, 116)) {
			t.Fatalf("partial version: %x", info)
		}
		name := make([]byte, 24)
		name[3] = 1
		binary.BigEndian.PutUint16(name[10:], 8)
		query(0x9064, name)
		if binary.BigEndian.Uint16(name[6:]) == 0 || string(name[16:24]) != "VMCTL_SO" {
			t.Fatalf("name: %x", name)
		}
	}
}

func TestFlintComponentRejectsUnsupportedOperations(t *testing.T) {
	cases := []struct {
		name   string
		reg    uint16
		write  bool
		data   []byte
		status byte
	}{
		{"short capabilities", 0x907f, false, make([]byte, 68), 7},
		{"short status", 0x9060, false, make([]byte, 12), 7},
		{"unknown component", 0x9060, false, append([]byte{0, 0, 0, 1}, make([]byte, 12)...), 7},
		{"short info", 0x9061, false, make([]byte, 20), 7},
		{"flash read", 0x9063, false, make([]byte, 144), 6},
	}
	for _, reg := range []uint16{0x907f, 0x9060, 0x9061, 0x9062, 0x9063, 0x9064} {
		cases = append(cases, struct {
			name   string
			reg    uint16
			write  bool
			data   []byte
			status byte
		}{"write", reg, true, make([]byte, 148), 6})
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			status, err := access(t.Context(), nil, control.DPU, tc.reg, tc.write, tc.data)
			if err != nil || status != tc.status {
				t.Fatalf("%04x: status=%d want=%d error=%v", tc.reg, status, tc.status, err)
			}
		})
	}
}

func TestFlintQueryBoundsAndSelectors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reg    uint16
		data   []byte
		modify func([]byte)
	}{
		{"info component", 0x9061, make([]byte, 148), func(b []byte) { b[3] = 1 }},
		{"info device", 0x9061, make([]byte, 148), func(b []byte) { b[1] = 1 }},
		{"info device type", 0x9061, make([]byte, 148), func(b []byte) { b[7] = 1 }},
		{"info type", 0x9061, make([]byte, 148), func(b []byte) { b[11] = 31 }},
		{"info offset", 0x9061, make([]byte, 148), func(b []byte) { binary.BigEndian.PutUint32(b[16:], 0xffffffff) }},
		{"info length", 0x9061, make([]byte, 148), func(b []byte) { binary.BigEndian.PutUint16(b[22:], 129) }},
		{"string type", 0x9064, make([]byte, 24), func(b []byte) { b[3] = 255 }},
		{"string offset", 0x9064, make([]byte, 24), func(b []byte) { b[3] = 1; binary.BigEndian.PutUint16(b[8:], 65535) }},
		{"string length", 0x9064, make([]byte, 24), func(b []byte) { b[3] = 1; binary.BigEndian.PutUint16(b[10:], 9) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tc.modify(tc.data)
			before := append([]byte(nil), tc.data...)
			status, err := access(t.Context(), nil, control.Host, tc.reg, false, tc.data)
			if err != nil || status != 7 || !bytes.Equal(before, tc.data) {
				t.Fatalf("status=%d error=%v request=%x response=%x", status, err, before, tc.data)
			}
		})
	}
	// Unimplemented MCAM pages must not repeat the base-page capabilities.
	for _, page := range []byte{1, 2, 255} {
		data := make([]byte, 72)
		data[3] = page
		status, err := access(t.Context(), nil, control.Host, 0x907f, false, data)
		if err != nil || status != 0 || data[3] != page || !bytes.Equal(data[4:], make([]byte, 68)) {
			t.Fatalf("page %d: %x, %d, %v", page, data, status, err)
		}
	}
}

func TestFlintStringsCanBeReadInChunks(t *testing.T) {
	for _, kind := range []byte{1, 2, 3, 4} {
		var result []byte
		for offset := 0; ; {
			data := make([]byte, 24)
			data[3] = kind
			binary.BigEndian.PutUint16(data[8:], uint16(offset))
			binary.BigEndian.PutUint16(data[10:], 8)
			status, err := access(t.Context(), nil, control.Host, 0x9064, false, data)
			if err != nil || status != 0 {
				t.Fatalf("status=%d error=%v", status, err)
			}
			count := int(binary.BigEndian.Uint16(data[10:]))
			total := int(binary.BigEndian.Uint16(data[6:]))
			if count == 0 || count > 8 || offset+count > total {
				t.Fatalf("invalid chunk: %x", data)
			}
			result = append(result, data[16:16+count]...)
			offset += count
			if offset == total {
				break
			}
		}
		if result[len(result)-1] != 0 || !bytes.Contains(result, []byte("VMCTL")) && !bytes.Contains(result, []byte("vmctl")) {
			t.Fatalf("identity: %q", result)
		}
	}
}

// NICo requires vendor Flint to report both numeric version and release date.
func TestFlintSoftwareReleaseInventory(t *testing.T) {
	for _, pending := range []byte{0, 0x80} {
		info := make([]byte, 148)
		info[0], info[11] = pending, 1
		binary.BigEndian.PutUint16(info[22:], 128)
		status, err := access(t.Context(), nil, control.DPU, 0x9061, false, info)
		if err != nil || status != 0 {
			t.Fatalf("query: status=%d err=%v", status, err)
		}
		payload := info[24:]
		if binary.BigEndian.Uint32(payload[4:]) != 0x01000000 {
			t.Fatalf("software release version: %x", payload[4:8])
		}
		if payload[0]&0x20 == 0 || !bytes.Equal(payload[12:16], []byte{0x20, 0x26, 0x10, 0x03}) {
			t.Fatalf("software release date: flags=%x date=%x", payload[0], payload[12:16])
		}
		if string(bytes.TrimRight(payload[32:], "\x00")) != "VMCTL_SOFTWARE" {
			t.Fatal("software identity must not claim vendor firmware")
		}
	}
}

func TestFlintDescriptionIdentifiesDPU(t *testing.T) {
	for _, tc := range []struct {
		role control.Role
		want string
	}{
		{control.DPU, "vmctl modeled BlueField-3 DPU"},
		{control.Host, "vmctl modeled mlx5 device"},
	} {
		data := make([]byte, 80)
		data[3] = 2
		binary.BigEndian.PutUint16(data[10:], 64)
		status, err := access(t.Context(), nil, tc.role, 0x9064, false, data)
		if err != nil || status != 0 {
			t.Fatalf("description: status=%d error=%v", status, err)
		}
		got := string(bytes.TrimRight(data[16:], "\x00"))
		if got != tc.want {
			t.Fatalf("role %v description = %q, want %q", tc.role, got, tc.want)
		}
	}
}
