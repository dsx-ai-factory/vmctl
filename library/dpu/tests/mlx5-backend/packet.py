#!/usr/bin/env python3
"""Run as root in a deployed DPU: prove p0 TX crosses server, TAP, and OVS."""
import pathlib
import socket
import time
import uuid

marker = b'mlx5-backend-test:' + uuid.uuid4().bytes
source = bytes.fromhex(pathlib.Path('/sys/class/net/p0/address').read_text().strip().replace(':', ''))
frame = b'\xff' * 6 + source + b'\x88\xb5' + marker
frame = frame.ljust(60, b'\x00')
with socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(3)) as rx:
    rx.bind(('p0virt', 0))
    rx.settimeout(1)
    with socket.socket(socket.AF_PACKET, socket.SOCK_RAW) as tx:
        tx.bind(('p0', 0))
        deadline = time.monotonic() + 10
        while time.monotonic() < deadline:
            tx.send(frame)
            try:
                while time.monotonic() < deadline:
                    data = rx.recv(65535)
                    if marker in data:
                        print('PASS: p0 -> server BAR -> backend TAP -> private OVS -> p0virt')
                        raise SystemExit(0)
            except TimeoutError:
                pass
raise SystemExit('FAIL: no test frame reached p0virt')
