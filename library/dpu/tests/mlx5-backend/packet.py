#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Run as root in a DPU: verify both physical uplinks and no cross-port leakage."""
import pathlib
import select
import socket
import time
import uuid

receivers = []
try:
    for name in ('p0virt', 'p1virt'):
        rx = socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(3))
        rx.bind((name, 0))
        receivers.append(rx)
    for uplink in range(2):
        marker = b'mlx5-backend-test:' + uuid.uuid4().bytes
        source = bytes.fromhex(pathlib.Path(f'/sys/class/net/p{uplink}/address').read_text().strip().replace(':', ''))
        frame = (b'\xff' * 6 + source + b'\x88\xb5' + marker).ljust(60, b'\x00')
        seen = False
        with socket.socket(socket.AF_PACKET, socket.SOCK_RAW) as tx:
            tx.bind((f'p{uplink}', 0))
            deadline = time.monotonic() + 5
            while time.monotonic() < deadline:
                tx.send(frame)
                for rx in select.select(receivers, [], [], 0.1)[0]:
                    data = rx.recv(65535)
                    if marker in data:
                        if rx is not receivers[uplink]:
                            raise SystemExit(f'FAIL: p{uplink} frame leaked to the other physical uplink')
                        seen = True
        if not seen:
            raise SystemExit(f'FAIL: no p{uplink} test frame reached p{uplink}virt')
        print(f'PASS: p{uplink} -> server BAR -> own TAP -> private OVS -> p{uplink}virt; no cross-uplink leakage')
finally:
    for rx in receivers:
        rx.close()
