// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package bootstream validates BFB records before a boot consumer may use them.
// The wire layout and CRC follow upstream Mellanox/rshim-user-space's
// scripts/mlx-mkbfb at 3635c268efac78e2d62e0e874fb8c9ef3f5bfc0d.
// Validation establishes framing/integrity, not signature trust or bootability.
package bootstream

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"

	"github.com/nvidia-dev/vmctl/internal/diagnostic"
)

var ErrFormat = errors.New("invalid BFB stream")
var ErrChecksum = errors.New("BFB checksum mismatch")
var ErrLimit = errors.New("BFB resource limit exceeded")

const magic = 0x13026642
const headerBytes = 24

type Limits struct {
	Bytes  int64
	Images int
}

// Image is a validated range in the caller-owned immutable input. Following is
// retained as firmware metadata: concatenated BFB/config streams may contain
// more than one final record. No firmware or image is executed by this package.
type Image struct {
	ID          uint8
	Version     uint8
	NextVersion uint8
	Minor       uint8
	Offset      int64
	Size        int64
	CRC         uint32
	Following   uint64
}

func invalid(offset int64, condition string, cause error, fields ...diagnostic.Field) error {
	return &diagnostic.Error{Code: diagnostic.CodeInvalidInput, Summary: "RShim BFB stream is invalid", Fields: append([]diagnostic.Field{{Label: "byte offset", Value: fmt.Sprint(offset)}, {Label: "condition", Value: condition}}, fields...), Cause: cause}
}
func readAt(r io.ReaderAt, p []byte, offset int64) error {
	n, err := r.ReadAt(p, offset)
	if err == nil && n != len(p) {
		err = io.ErrUnexpectedEOF
	}
	if err != nil {
		return &diagnostic.Error{Code: diagnostic.CodeUnavailable, Summary: "RShim BFB stream cannot be read", Fields: []diagnostic.Field{{Label: "byte offset", Value: fmt.Sprint(offset)}, {Label: "expected bytes", Value: fmt.Sprint(len(p))}, {Label: "actual bytes", Value: fmt.Sprint(n)}}, Cause: err}
	}
	return nil
}

// Index verifies every payload (including its 8-byte alignment padding) with
// bounded working memory. Callers own staging, synchronization, and removal of
// rejected inputs. Nothing is accepted merely because the FIFO drained.
func Index(ctx context.Context, r io.ReaderAt, size int64, limits Limits) ([]Image, error) {
	if limits.Bytes <= 0 || limits.Images <= 0 {
		return nil, invalid(0, "positive byte and image limits are required", ErrLimit)
	}
	if size <= 0 || size > limits.Bytes {
		return nil, invalid(0, "stream size is outside the allowed range", ErrLimit, diagnostic.Field{Label: "actual bytes", Value: fmt.Sprint(size)}, diagnostic.Field{Label: "maximum bytes", Value: fmt.Sprint(limits.Bytes)})
	}
	var result []Image
	buffer := make([]byte, 64<<10)
	for offset := int64(0); offset < size; {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(result) == limits.Images {
			return nil, invalid(offset, "too many image records", ErrLimit, diagnostic.Field{Label: "maximum images", Value: fmt.Sprint(limits.Images)})
		}
		if size-offset < headerBytes {
			return nil, invalid(offset, "truncated image header", ErrFormat)
		}
		var raw [headerBytes]byte
		if err := readAt(r, raw[:], offset); err != nil {
			return nil, err
		}
		w0, w1, w2 := binary.LittleEndian.Uint64(raw[:8]), binary.LittleEndian.Uint64(raw[8:16]), binary.LittleEndian.Uint64(raw[16:])
		major, minor, length := uint8(w0>>32)&15, uint8(w0>>36)&15, uint8(w0>>52)&15 // #nosec G115 -- These packed header fields intentionally retain only their low four bits.
		if uint32(w0) != magic {                                                     // #nosec G115 -- The BFB magic occupies the low 32 bits; upper bits contain separate header fields.
			return nil, invalid(offset, "header magic mismatch", ErrFormat)
		}
		if major != 1 || minor > 2 || length != 3 {
			return nil, invalid(offset, "unsupported header format", ErrFormat, diagnostic.Field{Label: "version", Value: fmt.Sprintf("%d.%d", major, minor)}, diagnostic.Field{Label: "header words", Value: fmt.Sprint(length)})
		}
		image := Image{ID: uint8(w0 >> 56), Version: uint8(w0>>48) & 15, NextVersion: uint8(w0>>44) & 15, Minor: minor, Offset: offset + headerBytes, Size: int64(uint32(w1)), CRC: uint32(w1 >> 32), Following: w2} // #nosec G115 -- Packed fields deliberately discard neighboring bits; size is the low 32 bits of w1.
		padded := (image.Size + 7) &^ 7
		if padded > size-image.Offset {
			return nil, invalid(offset, "truncated image payload", ErrFormat, diagnostic.Field{Label: "image ID", Value: fmt.Sprint(image.ID)}, diagnostic.Field{Label: "expected padded bytes", Value: fmt.Sprint(padded)}, diagnostic.Field{Label: "available bytes", Value: fmt.Sprint(size - image.Offset)})
		}
		checksum := uint32(0)
		for consumed := int64(0); consumed < padded; {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			chunk := buffer[:min(int64(len(buffer)), padded-consumed)]
			if err := readAt(r, chunk, image.Offset+consumed); err != nil {
				return nil, err
			}
			checksum = crc32.Update(checksum, crc32.IEEETable, chunk)
			consumed += int64(len(chunk))
		}
		if checksum != image.CRC {
			return nil, invalid(offset, "payload CRC mismatch", ErrChecksum, diagnostic.Field{Label: "image ID", Value: fmt.Sprint(image.ID)}, diagnostic.Field{Label: "expected CRC", Value: fmt.Sprintf("%08x", image.CRC)}, diagnostic.Field{Label: "actual CRC", Value: fmt.Sprintf("%08x", checksum)})
		}
		result = append(result, image)
		offset = image.Offset + padded
	}
	var following uint64
	for i := len(result) - 1; i >= 0; i-- {
		image := result[i]
		if image.Following&^following != 0 {
			return nil, invalid(image.Offset-headerBytes, "declared following images are missing", ErrFormat, diagnostic.Field{Label: "missing image bitmap", Value: fmt.Sprintf("%016x", image.Following&^following)})
		}
		if image.ID < 64 {
			following |= uint64(1) << image.ID
		}
	}
	return result, nil
}
