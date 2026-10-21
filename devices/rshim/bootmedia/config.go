// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0
package bootmedia

import "fmt"

// configArchive carries the bounded, opaque guest configuration in a second
// newc archive. Linux supports concatenated compressed/uncompressed archives:
// https://www.kernel.org/doc/html/latest/driver-api/early-userspace/buffer-format.html
// The original compressed initramfs is preserved. The stock installer sources
// /etc/bf.cfg inside the DPU guest; no configuration executes on the host.
func configArchive(config []byte, compressedSize int64) []byte {
	if len(config) == 0 {
		return nil
	}
	archive := make([]byte, 0, len(config)+512)
	for i, entry := range []struct {
		name string
		mode uint32
		data []byte
	}{
		{"etc", 0o040755, nil},
		{"etc/bf.cfg", 0o100600, config},
		{"TRAILER!!!", 0, nil},
	} {
		archive = append(archive, "070701"...)
		links := uint32(1)
		if entry.mode&0o040000 != 0 {
			links = 2
		}
		for _, value := range []uint32{uint32(i + 1), entry.mode, 0, 0, links, 0, uint32(len(entry.data)), 0, 0, 0, 0, uint32(len(entry.name) + 1), 0} { // #nosec G115 -- IndexBoot bounds config to 1 MiB; the three fixed entries have names of at most 10 bytes.
			archive = fmt.Appendf(archive, "%08x", value)
		}
		archive = append(archive, entry.name...)
		archive = append(archive, 0)
		archive = append(archive, make([]byte, (-len(archive))&3)...)
		archive = append(archive, entry.data...)
		archive = append(archive, make([]byte, (-len(archive))&3)...)
	}
	// Uncompressed headers need 4-byte alignment in the complete initramfs.
	return append(make([]byte, (-compressedSize)&3), archive...)
}
