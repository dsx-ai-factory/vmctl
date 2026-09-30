#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Check the kernel's client VPD against the device server's board identity."""
from pathlib import Path
import re
import sys


def main():
    expected = sys.argv[1]
    assert re.fullmatch(r"VM[0-9A-F]{24}", expected), expected
    functions = [path for path in Path("/sys/bus/pci/devices").iterdir()
                 if (path / "vendor").read_text().strip() == "0x15b3"
                 and (path / "device").read_text().strip() == "0xa2d6"]
    assert len(functions) == 1, functions
    path = functions[0]
    data = (path / "vpd").read_bytes()
    assert data[0] == 0x82
    offset = 3 + int.from_bytes(data[1:3], "little")
    assert data[3:offset] == b"vmctl mlx5 device"
    assert data[offset] == 0x90
    end = offset + 3 + int.from_bytes(data[offset + 1:offset + 3], "little")
    offset += 3
    fields = {}
    while offset < end:
        assert offset + 3 <= end
        length = data[offset + 2]
        assert offset + 3 + length <= end
        key = data[offset:offset + 2]
        assert key not in fields
        fields[key] = data[offset + 3:offset + 3 + length]
        offset += 3 + length
    assert fields[b"SN"].decode("ascii") == expected
    assert fields[b"PN"] == b"VM-MLX5-BF2"
    assert len(fields[b"RV"]) == 1 and sum(data[:end]) % 256 == 0
    assert data[end:] == b"\x78"
    print(f"MLX5_VPD_PASSED bdf={path.name} serial={expected}")


if __name__ == "__main__":
    main()
