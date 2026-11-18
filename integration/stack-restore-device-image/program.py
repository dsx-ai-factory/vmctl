# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: MIT
import mmap, pathlib, struct, sys
p, = [p for p in pathlib.Path('/sys/bus/pci/devices').iterdir() if
      (p/'vendor').read_text().strip()=='0x1b36' and (p/'device').read_text().strip()=='0x1020']
if sys.argv[1]=='program':
    with (p/'config').open('r+b',buffering=0) as config:
        config.seek(4)
        command,=struct.unpack('<H',config.read(2))
        config.seek(4)
        config.write(struct.pack('<H',command|2))
with (p/'resource0').open('r+b',buffering=0) as resource:
    with mmap.mmap(resource.fileno(),4096) as registers:
        if sys.argv[1]=='program': registers[:8]=struct.pack('<Q',0x1234abcdef)
        assert struct.unpack('<Q',registers[:8])[0]==0x1234abcdef, 'captured device register changed'
print('PASS: captured native register value')
