#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
# Run after stack up, before installing host daemons or replacing the target OS.
set -euo pipefail
for n in 1 2; do
    vm shell "rshim-dpf-dpu-$n" -- sudo timeout 45s python3 - <<'PY'
import os
import pathlib
boot = pathlib.Path('/proc/sys/kernel/random/boot_id').read_text().strip()
data = memoryview(b'RSHIM_UNATTENDED_UART_OUTPUT\r\n' * 75000)
total = len(data)
fd = os.open('/dev/ttyAMA0', os.O_WRONLY | os.O_NOCTTY)
try:
    while data:
        count = os.write(fd, data)
        if count <= 0:
            raise OSError('UART made no progress without a host reader')
        data = data[count:]
finally:
    os.close(fd)
assert pathlib.Path('/proc/sys/kernel/random/boot_id').read_text().strip() == boot
print(f'Unattended UART drained {total} bytes; guest remains responsive, boot={boot}.')
PY
done
