// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package model

import (
	"math/rand"
	"testing"
)

// referenceGet and referenceSet are the original bit-by-bit implementations,
// kept only in the test to check getField/setField's byte-aligned fast path
// against every offset and width it could ever see, not just the field
// shapes exercised incidentally by other tests.
func referenceGet(b []byte, f wireField) uint64 {
	var value uint64
	for bit := f.offset; bit < f.offset+f.width; bit++ {
		value = value<<1 | uint64((b[bit/8]>>uint(7-bit%8))&1)
	}
	return value
}

func referenceSet(b []byte, f wireField, value uint64) {
	for i := 0; i < f.width; i++ {
		bit := f.offset + i
		mask := byte(1 << uint(7-bit%8))
		b[bit/8] = b[bit/8]&^mask | byte((value>>uint(f.width-1-i))&1)*mask
	}
}

func TestFieldFastPathMatchesReferenceBitLoop(t *testing.T) {
	rng := rand.New(rand.NewSource(1))
	const bufSize = 64
	for trial := 0; trial < 2000; trial++ {
		width := 1 + rng.Intn(64)
		maxOffset := bufSize*8 - width
		if maxOffset < 0 {
			continue
		}
		offset := rng.Intn(maxOffset + 1)
		f := wireField{offset: offset, width: width}
		value := rng.Uint64()
		if width < 64 {
			value &= (uint64(1) << width) - 1
		}

		want := make([]byte, bufSize)
		referenceSet(want, f, value)
		got := make([]byte, bufSize)
		setField(got, f, value)
		if string(want) != string(got) {
			t.Fatalf("offset=%d width=%d value=%x: setField wrote %x, reference wrote %x", offset, width, value, got, want)
		}

		buf := make([]byte, bufSize)
		rng.Read(buf)
		referenceValue := referenceGet(buf, f)
		fastValue := getField(buf, f)
		if referenceValue != fastValue {
			t.Fatalf("offset=%d width=%d: getField=%x, reference=%x", offset, width, fastValue, referenceValue)
		}
	}
}

func BenchmarkGetFieldByteAligned32(b *testing.B) {
	buf := make([]byte, 64)
	f := wireField{offset: 64, width: 32}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = getField(buf, f)
	}
}

func BenchmarkGetFieldUnaligned4(b *testing.B) {
	buf := make([]byte, 64)
	f := wireField{offset: 8, width: 4}
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = getField(buf, f)
	}
}
