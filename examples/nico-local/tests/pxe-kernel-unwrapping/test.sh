#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

set -euo pipefail

test_dir=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)
repo_root=$(cd -- "$test_dir/../../../.." && pwd)
helper=$repo_root/library/nico/lab/boot-artifacts/unwrap-vendor-uki.py
work_dir=$(mktemp -d "${TMPDIR:-/tmp}/nico-pxe-kernel.XXXXXX")
trap 'rm -rf -- "$work_dir"' EXIT HUP INT TERM

python3 - "$work_dir" <<'PY'
from pathlib import Path
import struct
import sys


def align(value: int, boundary: int) -> int:
    return (value + boundary - 1) // boundary * boundary


def pe_image(sections: list[tuple[str, bytes]], relocations: bool) -> bytes:
    pe_offset = 0x40
    optional_size = 0xF0
    header_size = align(pe_offset + 24 + optional_size + (40 * len(sections)), 0x200)
    raw_offset = header_size
    virtual_address = 0x1000
    entries = []
    for name, payload in sections:
        raw_size = align(len(payload), 0x200)
        entries.append((name, payload, raw_offset, raw_size, virtual_address))
        raw_offset += raw_size
        virtual_address += align(len(payload), 0x1000)

    image = bytearray(raw_offset)
    image[:2] = b'MZ'
    struct.pack_into('<I', image, 0x3C, pe_offset)
    image[pe_offset : pe_offset + 4] = bytes((0x50, 0x45, 0, 0))
    struct.pack_into(
        '<HHIIIHH', image, pe_offset + 4,
        0xAA64, len(entries), 0, 0, 0, optional_size, 0x0206,
    )
    optional_offset = pe_offset + 24
    struct.pack_into('<H', image, optional_offset, 0x20B)
    struct.pack_into('<I', image, optional_offset + 108, 16)
    if relocations:
        reloc = next(entry for entry in entries if entry[0] == '.reloc')
        struct.pack_into('<II', image, optional_offset + 112 + (5 * 8), reloc[4], len(reloc[1]))

    section_table = optional_offset + optional_size
    for index, (name, payload, offset, raw_size, address) in enumerate(entries):
        entry_offset = section_table + (index * 40)
        encoded_name = name.encode('ascii')
        image[entry_offset : entry_offset + len(encoded_name)] = encoded_name
        struct.pack_into(
            '<IIIIIIHHI', image, entry_offset + 8,
            len(payload), address, raw_size, offset, 0, 0, 0, 0, 0x40000040,
        )
        image[offset : offset + len(payload)] = payload
    return bytes(image)


directory = Path(sys.argv[1])
inner = pe_image([('.text', b'relocation-free-kernel'), ('.data', b'data')], False)
vendor = pe_image(
    [('.text', b'vendor-stub'), ('.reloc', b'relocation-table'), ('.linux', inner)],
    True,
)
bad = pe_image([('.text', b'relocatable-kernel'), ('.reloc', b'relocation-table')], True)
(directory / 'inner.efi').write_bytes(inner)
(directory / 'vendor.efi').write_bytes(vendor)
(directory / 'clean.efi').write_bytes(inner)
(directory / 'bad.efi').write_bytes(bad)
PY

python3 "$helper" --kernel "$work_dir/vendor.efi" >"$work_dir/vendor.stdout"
cmp "$work_dir/vendor.efi" "$work_dir/inner.efi"
grep -Fq 'unwrapped 1 vendor UKI layer(s)' "$work_dir/vendor.stdout"

python3 "$helper" --kernel "$work_dir/clean.efi" >"$work_dir/clean.stdout"
cmp "$work_dir/clean.efi" "$work_dir/inner.efi"
grep -Fq 'verified relocation-free ARM64 kernel' "$work_dir/clean.stdout"

if python3 "$helper" --kernel "$work_dir/bad.efi" 2>"$work_dir/bad.stderr"; then
  printf 'relocatable ARM64 kernel without a nested payload unexpectedly passed\n' >&2
  exit 1
fi
grep -Fq 'has base relocations but no vendor UKI .linux payload' \
  "$work_dir/bad.stderr"

printf 'NICo-local unwraps vendor UKIs before building the ARM64 Scout UKI.\n'
