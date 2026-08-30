#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Remove vendor UKI wrappers before mkosi embeds an ARM64 kernel in Scout."""

from __future__ import annotations

import glob
import os
from pathlib import Path
import stat
import struct
import sys
import tempfile


ARM64_MACHINE = 0xAA64
MAX_WRAPPER_DEPTH = 4


class KernelFormatError(ValueError):
    """The candidate kernel cannot be safely embedded in a systemd UKI."""


def unpack_from(fmt: str, data: bytes, offset: int, description: str) -> tuple[int, ...]:
    size = struct.calcsize(fmt)
    if offset < 0 or offset + size > len(data):
        raise KernelFormatError(f"truncated {description}")
    return struct.unpack_from(fmt, data, offset)


def parse_pe(data: bytes) -> tuple[int, tuple[int, int], list[dict[str, int | str]]]:
    if len(data) < 64 or data[:2] != b"MZ":
        raise KernelFormatError("kernel is not a PE image")

    (pe_offset,) = unpack_from("<I", data, 0x3C, "DOS header")
    if pe_offset + 24 > len(data) or data[pe_offset : pe_offset + 4] != bytes((0x50, 0x45, 0, 0)):
        raise KernelFormatError("kernel has an invalid PE signature")

    machine, section_count, _, _, _, optional_size, _ = unpack_from(
        "<HHIIIHH", data, pe_offset + 4, "COFF header"
    )
    optional_offset = pe_offset + 24
    (optional_magic,) = unpack_from("<H", data, optional_offset, "optional header")
    if optional_magic != 0x20B:
        raise KernelFormatError(f"kernel is not a PE32+ image: 0x{optional_magic:04x}")
    if optional_size < 112:
        raise KernelFormatError("kernel PE32+ optional header is too small")

    (directory_count,) = unpack_from(
        "<I", data, optional_offset + 108, "PE data-directory count"
    )
    relocation = (0, 0)
    if directory_count > 5:
        if optional_size < 160:
            raise KernelFormatError("kernel PE relocation directory is truncated")
        relocation = unpack_from(
            "<II", data, optional_offset + 112 + (5 * 8), "PE relocation directory"
        )

    section_table = optional_offset + optional_size
    if section_table + (section_count * 40) > len(data):
        raise KernelFormatError("kernel PE section table is truncated")

    sections: list[dict[str, int | str]] = []
    for index in range(section_count):
        offset = section_table + (index * 40)
        name = data[offset : offset + 8].split(bytes((0,)), 1)[0].decode(
            "ascii", "replace"
        )
        virtual_size, _, raw_size, raw_offset, relocation_offset = unpack_from(
            "<IIIII", data, offset + 8, f"PE section {name}"
        )
        (relocation_count,) = unpack_from(
            "<H", data, offset + 32, f"PE section {name} relocation count"
        )
        sections.append(
            {
                "name": name,
                "virtual_size": virtual_size,
                "raw_size": raw_size,
                "raw_offset": raw_offset,
                "relocation_offset": relocation_offset,
                "relocation_count": relocation_count,
            }
        )

    return machine, relocation, sections


def extract_linux_section(data: bytes, section: dict[str, int | str]) -> bytes:
    raw_offset = int(section["raw_offset"])
    raw_size = int(section["raw_size"])
    virtual_size = int(section["virtual_size"])
    if virtual_size <= 0 or virtual_size > raw_size:
        raise KernelFormatError("vendor UKI .linux section has an invalid size")
    if raw_offset <= 0 or raw_offset + raw_size > len(data):
        raise KernelFormatError("vendor UKI .linux section extends outside the image")
    return data[raw_offset : raw_offset + virtual_size]


def unwrap_kernel(data: bytes) -> tuple[bytes, int]:
    wrappers = 0
    while True:
        machine, relocation, sections = parse_pe(data)
        if machine != ARM64_MACHINE:
            raise KernelFormatError(f"kernel PE machine is not ARM64: 0x{machine:04x}")

        linux_sections = [section for section in sections if section["name"] == ".linux"]
        if not linux_sections:
            if relocation != (0, 0):
                raise KernelFormatError(
                    "ARM64 kernel has base relocations but no vendor UKI .linux payload"
                )
            for section in sections:
                if int(section["relocation_offset"]) or int(section["relocation_count"]):
                    raise KernelFormatError(
                        f"ARM64 kernel section {section['name']} contains relocations"
                    )
            return data, wrappers

        if len(linux_sections) != 1:
            raise KernelFormatError("vendor UKI must contain exactly one .linux section")
        if wrappers >= MAX_WRAPPER_DEPTH:
            raise KernelFormatError(
                f"vendor UKI nesting exceeds {MAX_WRAPPER_DEPTH} layers"
            )
        data = extract_linux_section(data, linux_sections[0])
        wrappers += 1


def replace_kernel(path: Path, data: bytes) -> None:
    mode = stat.S_IMODE(path.stat().st_mode)
    descriptor, temporary_name = tempfile.mkstemp(
        prefix=f".{path.name}.", dir=path.parent
    )
    try:
        with os.fdopen(descriptor, "wb") as temporary:
            temporary.write(data)
            temporary.flush()
            os.fsync(temporary.fileno())
            os.fchmod(temporary.fileno(), mode)
        os.replace(temporary_name, path)
    except BaseException:
        try:
            os.unlink(temporary_name)
        except FileNotFoundError:
            pass
        raise


def kernel_paths(arguments: list[str]) -> list[Path]:
    if arguments in ([], ["final"]):
        return [Path(path) for path in sorted(glob.glob("/lib/modules/*/vmlinuz"))]
    if len(arguments) == 2 and arguments[0] == "--kernel":
        return [Path(arguments[1])]
    raise KernelFormatError("usage: unwrap-vendor-uki.py [final|--kernel PATH]")


def main(arguments: list[str]) -> int:
    try:
        paths = kernel_paths(arguments)
        if not paths:
            raise KernelFormatError("no ARM64 kernel images were found")
        for path in paths:
            original = path.read_bytes()
            unwrapped, wrappers = unwrap_kernel(original)
            if wrappers:
                replace_kernel(path, unwrapped)
                print(f"unwrapped {wrappers} vendor UKI layer(s) from {path}")
            else:
                print(f"verified relocation-free ARM64 kernel {path}")
        return 0
    except (KernelFormatError, OSError) as error:
        print(f"cannot prepare ARM64 kernel for Scout UKI: {error}", file=sys.stderr)
        return 1


if __name__ == "__main__":
    raise SystemExit(main(sys.argv[1:]))
