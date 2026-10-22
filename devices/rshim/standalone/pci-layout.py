#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Verify the guest-visible SR-IOV routing IDs leave RShim's function free."""
import json
from pathlib import Path
import struct


def inspect(bus):
    pf = Path(f"/sys/bus/pci/devices/0000:{bus:02x}:00.0")
    config = (pf / "config").read_bytes()
    offset, visited = 0x100, set()
    while offset and offset not in visited:
        visited.add(offset)
        header = struct.unpack_from("<I", config, offset)[0]
        if header & 0xFFFF == 0x10:  # PCI_EXT_CAP_ID_SRIOV
            total = struct.unpack_from("<H", config, offset + 0x0E)[0]
            first, stride = struct.unpack_from("<HH", config, offset + 0x14)
            if total != 2 or first != 8 or stride != 1:
                raise RuntimeError(f"{pf.name}: unexpected SR-IOV layout {(total, first, stride)}")
            ids = [(bus << 8) + first + i * stride for i in range(total)]
            if (bus << 8) + 2 in ids:
                raise RuntimeError(f"{pf.name}: VF routing ID collides with RShim")
            rshim = pf.with_name(f"0000:{bus:02x}:00.2")
            if (rshim / "device").read_text().strip() != "0xc2d4":
                raise RuntimeError(f"{rshim.name}: RShim sibling is absent")
            return {"pf": pf.name, "rshim": rshim.name, "vf_offset": first,
                    "vf_stride": stride, "total_vfs": total,
                    "vf_routing_ids": [f"{rid:04x}" for rid in ids]}
        offset = header >> 20
    raise RuntimeError(f"{pf.name}: no valid SR-IOV capability")


print(json.dumps([inspect(8), inspect(9)], indent=2))
