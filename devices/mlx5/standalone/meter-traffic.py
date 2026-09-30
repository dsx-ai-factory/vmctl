#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Send or count uniquely tagged Ethernet frames through a VF representor."""
import argparse
import json
import socket
import struct
import time
from pathlib import Path


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("mode", choices=["send", "receive"])
    parser.add_argument("interface")
    parser.add_argument("token", help="16 hexadecimal digits identifying this run")
    parser.add_argument("--count", type=int, default=200)
    parser.add_argument("--offset", type=int, default=0, help="first sequence number when sending")
    parser.add_argument("--seconds", type=float, default=8)
    parser.add_argument("--interval", type=float, default=0.001, help="seconds between sent frames")
    parser.add_argument("--ready", type=Path)
    args = parser.parse_args()
    token = bytes.fromhex(args.token)
    if len(token) != 8 or not 1 <= args.count <= 10000 or not 0 < args.seconds <= 60 or not 0 <= args.interval <= 0.01 or not 0 <= args.offset <= 10000 - args.count:
        parser.error("expected an 8-byte token, 1..10000 frames, 0..60 seconds, and a 0..0.01 second send interval")
    with socket.socket(socket.AF_PACKET, socket.SOCK_RAW, socket.htons(3 if args.mode == "receive" else 0x88B5)) as sock:
        sock.bind((args.interface, 0))
        start = time.monotonic()
        if args.mode == "send":
            source = bytes.fromhex(Path(f"/sys/class/net/{args.interface}/address").read_text().strip().replace(":", ""))
            for sequence in range(args.offset, args.offset + args.count):
                frame = b"\xff" * 6 + source + b"\x88\xb5" + token + struct.pack("!I", sequence) + bytes(34)
                if sock.send(frame) != len(frame):
                    raise RuntimeError("incomplete Ethernet frame send")
                if args.interval:
                    time.sleep(args.interval)
            result = {"sent": args.count, "seconds": time.monotonic() - start}
        else:
            sock.settimeout(0.2)
            if args.ready:
                args.ready.write_text("ready\n")
            sequences = set()
            background = {}
            while time.monotonic() - start < args.seconds:
                try:
                    frame, address = sock.recvfrom(2048)
                except socket.timeout:
                    continue
                if address[2] == socket.PACKET_OUTGOING:
                    continue
                if len(frame) >= 26 and frame[12:14] == b"\x88\xb5" and frame[14:22] == token:
                    sequence = struct.unpack("!I", frame[22:26])[0]
                    if sequence >= args.count:
                        raise RuntimeError("received a sequence outside the test range")
                    sequences.add(sequence)
                elif len(frame) >= 14:
                    protocol = frame[12:14].hex()
                    background[protocol] = background.get(protocol, 0) + 1
            result = {"received": len(sequences), "seconds": time.monotonic() - start,
                      "first_sequences": sorted(sequences)[:8], "background": background}
        print(json.dumps(result), flush=True)


if __name__ == "__main__":
    main()
