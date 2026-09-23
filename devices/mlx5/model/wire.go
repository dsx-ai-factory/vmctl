// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

// Wire fields are numbered from the most significant bit of the first byte.
// Layout names are internal constants, never supplied by guest requests.
func field(layout, name string) wireField {
	f, ok := wireLayouts[layout].fields[name]
	if !ok {
		panic("unknown mlx5 wire field: " + layout + "." + name)
	}
	return f
}

func get(b []byte, layout, name string) uint64 {
	f := field(layout, name)
	if f.width > 64 || f.offset+f.width > len(b)*8 {
		return 0
	}
	var value uint64
	for bit := f.offset; bit < f.offset+f.width; bit++ {
		value = value<<1 | uint64((b[bit/8]>>uint(7-bit%8))&1)
	}
	return value
}

// get32 is for protocol identifiers whose declared width is at most 32 bits.
func get32(b []byte, layout, name string) uint32 {
	if field(layout, name).width > 32 {
		panic("mlx5 field exceeds a 32-bit identifier: " + layout + "." + name)
	}
	return uint32(get(b, layout, name) & 0xffffffff)
}

func set(b []byte, layout, name string, value uint64) {
	f := field(layout, name)
	if f.width > 64 || f.offset+f.width > len(b)*8 {
		panic("mlx5 output buffer cannot hold field: " + layout + "." + name)
	}
	for i := 0; i < f.width; i++ {
		bit := f.offset + i
		mask := byte(1 << uint(7-bit%8))
		b[bit/8] = b[bit/8]&^mask | byte((value>>uint(f.width-1-i))&1)*mask
	}
}

func section(b []byte, layout, name string) []byte {
	f := field(layout, name)
	start := f.offset / 8
	end := len(b)
	if f.width != 0 {
		end = start + f.width/8
	}
	if start > len(b) || end > len(b) {
		return nil
	}
	return b[start:end]
}
