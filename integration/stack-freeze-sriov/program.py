# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: MIT
"""Run inside the Linux guest, through vm shell, to program/check the fixture."""
import mmap
import pathlib
import struct
import sys
import subprocess

root = pathlib.Path('/sys/bus/pci/devices')

def devices(identifier):
    return sorted(p for p in root.iterdir() if
                  (p / 'vendor').read_text().strip() == '0x1b36' and
                  (p / 'device').read_text().strip() == identifier)

pf, = devices('0x1010')
if sys.argv[1] == 'program':
    # Linux's generic PF stub calls pci_enable_sriov and discovers the VFs
    # even when their devfns lie beyond an ordinary PCIe downstream slot scan.
    subprocess.run(['modprobe', 'pci-pf-stub'], check=True)
    pathlib.Path('/sys/bus/pci/drivers/pci-pf-stub/new_id').write_text('1b36 1010')
    (pf / 'sriov_numvfs').write_text('2')

vfs = devices('0x1011')
assert len(vfs) == 2, f'expected two enabled VFs, got {len(vfs)}'
for number, p in enumerate([pf] + vfs, 1):
    if sys.argv[1] == 'program':
        # The driverless functions have no probe routine enabling BAR decode.
        with (p / 'config').open('r+b', buffering=0) as config:
            config.seek(4)
            command, = struct.unpack('<H', config.read(2))
            config.seek(4)
            config.write(struct.pack('<H', command | 2))
    with (p / 'resource0').open('r+b', buffering=0) as resource:
        with mmap.mmap(resource.fileno(), 4096) as registers:
            expected = number * 0x1111
            if sys.argv[1] == 'program':
                registers[:8] = struct.pack('<Q', expected)
            actual, = struct.unpack('<Q', registers[:8])
            assert actual == expected, f'{p.name}: got {actual:#x}, expected {expected:#x}'
    if p != pf:
        continue  # VPD is a PF capability; VFs retain their independent BAR state.
    with (p / 'config').open('r+b', buffering=0) as config:
        config.seek(0x34)
        capability = config.read(1)[0]
        visited = set()
        while capability:
            assert capability not in visited, 'cyclic PCI capability list'
            visited.add(capability)
            config.seek(capability)
            kind, following = config.read(2)
            if kind == 3:
                break
            capability = following
        assert capability, f'{p.name}: VPD capability missing'
        if sys.argv[1] == 'program':
            config.seek(capability + 2)
            config.write(struct.pack('<H', 4))
        config.seek(capability + 2)
        command, value = struct.unpack('<HI', config.read(6))
        expected = 0x51a70000 | ((int((p / 'device').read_text(), 16) & 0xff) << 8) | 4
        assert command == 0x8004 and value == expected, f'{p.name}: VPD readback state was not preserved'
        config.seek(capability + 4)
        config.write(struct.pack('<I', 0xdeadbeef))
        config.seek(capability + 4)
        assert struct.unpack('<I', config.read(4))[0] == expected, 'VPD data became guest-writable'
print('PASS: enabled PF/VF topology, native registers, and read-only VPD readback state')
