#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Bounded TCP echo integrity test used only by the standalone guest workflow."""
import hashlib
import socket
import sys

PORT = 15201
PAYLOAD = bytes(range(256)) * 4096


def receive(connection, length):
    parts = []
    while length:
        chunk = connection.recv(min(length, 65536))
        if not chunk:
            raise RuntimeError("TCP stream ended before the expected payload")
        parts.append(chunk)
        length -= len(chunk)
    return b"".join(parts)


def main():
    if len(sys.argv) != 3 or sys.argv[1] not in ("serve", "test"):
        raise SystemExit("usage: traffic.py serve|test IP")
    mode, address = sys.argv[1:]
    if mode == "serve":
        with socket.socket() as listener:
            listener.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
            listener.bind((address, PORT))
            listener.listen(1)
            listener.settimeout(120)
            connection, _ = listener.accept()
            with connection:
                connection.settimeout(60)
                data = receive(connection, len(PAYLOAD))
                if data != PAYLOAD:
                    raise RuntimeError("TCP server received corrupted data")
                connection.sendall(data)
        return
    with socket.create_connection((address, PORT), timeout=30) as connection:
        connection.settimeout(60)
        connection.sendall(PAYLOAD)
        received = receive(connection, len(PAYLOAD))
    if received != PAYLOAD:
        raise RuntimeError("TCP client received corrupted data")
    print(f"TCP_BYTES_EACH_DIRECTION={len(received)} SHA256={hashlib.sha256(received).hexdigest()}")


if __name__ == "__main__":
    main()
