// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package bootstream

import (
	"context"
	"encoding/binary"
	"io"
	"unicode/utf8"
)

const MaxConfig = 1 << 20

// IndexBoot accepts the stock bfb-install stream: complete BFB records followed
// by optional bf.cfg text and up to seven FIFO alignment bytes. Configuration
// remains opaque guest data; it must never be evaluated by the host. Additional
// rootfs archives and arbitrary binary tails are deliberately unsupported.
func IndexBoot(ctx context.Context, source io.ReaderAt, size int64, limits Limits) ([]Image, []byte, error) {
	strict := func() ([]Image, []byte, error) {
		images, err := Index(ctx, source, size, limits)
		return images, nil, err
	}
	if size <= 0 || size > limits.Bytes || limits.Bytes <= 0 || limits.Images <= 0 {
		return strict()
	}
	offset := int64(0)
	for records := 0; offset < size; records++ {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if records >= limits.Images {
			return strict()
		}
		if size-offset < headerBytes {
			break
		}
		var header [headerBytes]byte
		if err := readAt(source, header[:], offset); err != nil {
			return nil, nil, err
		}
		if binary.LittleEndian.Uint32(header[:4]) != magic {
			break
		}
		// Index performs the authoritative version, header and CRC validation.
		length := int64(binary.LittleEndian.Uint32(header[8:12]))
		padded := (length + 7) &^ 7
		if padded > size-offset-headerBytes {
			return strict()
		}
		offset += headerBytes + padded
	}
	if offset == 0 || offset == size {
		return strict()
	}
	images, err := Index(ctx, source, offset, limits)
	if err != nil {
		return nil, nil, err
	}
	if images[len(images)-1].ID != 63 {
		return nil, nil, invalid(offset, "configuration must follow the final initramfs record", ErrFormat)
	}
	if size-offset > MaxConfig+7 {
		return nil, nil, invalid(offset, "configuration exceeds the 1 MiB limit", ErrLimit)
	}
	config := make([]byte, int(size-offset))
	if err := readAt(source, config, offset); err != nil {
		return nil, nil, err
	}
	end := len(config)
	for end > 0 && config[end-1] == 0 {
		end--
	}
	if len(config)-end > 7 || end == 0 || end > MaxConfig {
		return nil, nil, invalid(offset, "configuration or FIFO padding is invalid", ErrFormat)
	}
	config = config[:end]
	if !utf8.Valid(config) {
		return nil, nil, invalid(offset, "configuration must be UTF-8 text", ErrFormat)
	}
	for _, b := range config {
		if (b < 32 && b != '\n' && b != '\r' && b != '\t') || b == 127 {
			return nil, nil, invalid(offset, "configuration contains a control byte", ErrFormat)
		}
	}
	return images, config, nil
}
