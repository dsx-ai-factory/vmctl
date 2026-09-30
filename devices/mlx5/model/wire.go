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
	return getField(b, field(layout, name))
}

// getField is get's implementation, taking an already-resolved field instead
// of a (layout, name) pair to look up. Hot call sites that always reference
// the same field resolve it once, at package init, instead of on every call.
func getField(b []byte, f wireField) uint64 {
	if f.width > 64 || f.offset+f.width > len(b)*8 {
		return 0
	}
	// Byte-aligned fields (most wide fields: addresses, counters, IDs) read
	// as plain big-endian bytes instead of bit by bit. Narrow, unaligned
	// fields (single-bit flags, nibbles) keep the bit loop; it is cheap at
	// that width and byte-aligning it would gain nothing.
	if f.offset%8 == 0 && f.width%8 == 0 {
		start := f.offset / 8
		n := f.width / 8
		var value uint64
		for i := 0; i < n; i++ {
			value = value<<8 | uint64(b[start+i])
		}
		return value
	}
	var value uint64
	for bit := f.offset; bit < f.offset+f.width; bit++ {
		value = value<<1 | uint64((b[bit/8]>>uint(7-bit%8))&1)
	}
	return value
}

// get32 is for protocol identifiers whose declared width is at most 32 bits.
func get32(b []byte, layout, name string) uint32 {
	return get32Field(b, field32(layout, name))
}

// field32 resolves a field for use with get32Field, checking once that its
// declared width fits a 32-bit identifier instead of on every get32 call.
func field32(layout, name string) wireField {
	f := field(layout, name)
	if f.width > 32 {
		panic("mlx5 field exceeds a 32-bit identifier: " + layout + "." + name)
	}
	return f
}

// get32Field is get32's implementation for an already-resolved field. The
// width check happens once, where the field is resolved, not on every call.
func get32Field(b []byte, f wireField) uint32 {
	return uint32(getField(b, f) & 0xffffffff)
}

func set(b []byte, layout, name string, value uint64) {
	setField(b, field(layout, name), value)
}

// setField is set's implementation, taking an already-resolved field instead
// of a (layout, name) pair to look up.
func setField(b []byte, f wireField, value uint64) {
	if f.width > 64 || f.offset+f.width > len(b)*8 {
		panic("mlx5 output buffer cannot hold field")
	}
	if f.offset%8 == 0 && f.width%8 == 0 {
		start := f.offset / 8
		n := f.width / 8
		for i := 0; i < n; i++ {
			b[start+i] = byte(value >> uint(8*(n-1-i))) // #nosec G115 -- extracting one byte of value; truncation is the intended operation, not an overflow.
		}
		return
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
