// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package bootstream

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"io"
	"testing"
)

func fixture(t testing.TB) []byte {
	t.Helper()
	// Fixed wire values are independent of the parser. These two records are
	// deliberately not bootable firmware; CRCs include the zero padding.
	var data []byte
	for _, image := range []struct {
		id, following byte
		payload       string
		checksum      uint32
	}{
		{62, 1, "kernel-marker", 0x695d48e1},
		{63, 0, "initramfs", 0x8f9e44ef},
	} {
		record := make([]byte, 24+(len(image.payload)+7)&^7)
		binary.LittleEndian.PutUint64(record, 0x13026642|1<<32|2<<36|3<<52|uint64(image.id)<<56)
		binary.LittleEndian.PutUint64(record[8:], uint64(len(image.payload))|uint64(image.checksum)<<32)
		binary.LittleEndian.PutUint64(record[16:], uint64(image.following)<<63)
		copy(record[24:], image.payload)
		data = append(data, record...)
	}
	return data
}
func TestIndexWireFixtureAndPaddingCRC(t *testing.T) {
	data := fixture(t)
	images, err := Index(t.Context(), bytes.NewReader(data), int64(len(data)), Limits{1024, 4})
	if err != nil {
		t.Fatal(err)
	}
	if len(images) != 2 || images[0].ID != 62 || images[0].Offset != 24 || images[0].Size != 13 || images[1].ID != 63 || images[1].Offset != 64 || images[1].Size != 9 {
		t.Fatalf("images=%+v", images)
	}
	// The last byte of the first record is padding, but is integrity protected.
	data[39] ^= 1
	if _, err := Index(t.Context(), bytes.NewReader(data), int64(len(data)), Limits{1024, 4}); !errors.Is(err, ErrChecksum) {
		t.Fatalf("corrupted padding accepted: %v", err)
	}
}
func TestIndexRejectsTruncationAndResourceLimits(t *testing.T) {
	data := fixture(t)
	for _, length := range []int{1, 23, 24, 39, 40, 41, 63, 65, len(data) - 1} {
		if _, err := Index(t.Context(), bytes.NewReader(data[:length]), int64(length), Limits{1024, 4}); !errors.Is(err, ErrFormat) {
			t.Fatalf("truncation at %d: %v", length, err)
		}
	}
	for _, limit := range []Limits{{0, 1}, {1024, 0}, {1, 4}, {1024, 1}} {
		if _, err := Index(t.Context(), bytes.NewReader(data), int64(len(data)), limit); !errors.Is(err, ErrLimit) {
			t.Fatalf("limit=%+v error=%v", limit, err)
		}
	}
	data[0] = 0
	_, err := Index(t.Context(), bytes.NewReader(data), int64(len(data)), Limits{1024, 4})
	want := "RShim BFB stream is invalid\n  byte offset: 0\n  condition: header magic mismatch\n  system error: invalid BFB stream"
	if err == nil || err.Error() != want {
		t.Fatalf("error=%v", err)
	}
}

type failedReader struct{ cause error }

func (r failedReader) ReadAt([]byte, int64) (int, error) { return 0, r.cause }
func TestIndexPreservesIOFailuresAndCancellation(t *testing.T) {
	cause := io.ErrClosedPipe
	if _, err := Index(t.Context(), failedReader{cause}, 24, Limits{1024, 1}); !errors.Is(err, cause) {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := Index(ctx, bytes.NewReader(fixture(t)), 80, Limits{1024, 2}); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
func FuzzIndex(f *testing.F) {
	f.Add(fixture(f))
	f.Fuzz(func(t *testing.T, data []byte) {
		images, err := Index(t.Context(), bytes.NewReader(data), int64(len(data)), Limits{1 << 20, 64})
		if err != nil {
			return
		}
		for _, image := range images {
			if image.Offset < 24 || image.Size < 0 || image.Offset+image.Size > int64(len(data)) {
				t.Fatalf("unsafe range: %+v", image)
			}
		}
	})
}
