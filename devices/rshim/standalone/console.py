#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run in the host guest; authenticate through the real RShim console device."""
import argparse
import json
import os
import pathlib
import select
import time

from console_output import verify_fragmented_output

parser = argparse.ArgumentParser()
parser.add_argument("device")
parser.add_argument("--identity", required=True)
parser.add_argument("--shutdown", action="store_true")
parser.add_argument("--reboot", action="store_true")
parser.add_argument("--rshim-reset", action="store_true")
parser.add_argument("--disable-network", action="store_true")
args = parser.parse_args()
deadline = time.monotonic() + 90
while not pathlib.Path(args.device).exists():
    if time.monotonic() > deadline:
        raise TimeoutError(f"RShim daemon did not create {args.device}")
    time.sleep(0.2)
fd = os.open(args.device, os.O_RDWR | os.O_NOCTTY | os.O_NONBLOCK)
transcript = bytearray()

def send(data):
    data = data.encode()
    deadline = time.monotonic() + 20
    while data:
        if time.monotonic() > deadline:
            raise TimeoutError("console input blocked")
        if select.select([], [fd], [], 1)[1]:
            try:
                n = os.write(fd, data)
                data = data[n:]
            except BlockingIOError:
                continue

def expect(marker, timeout=90):
    start = len(transcript)
    deadline = time.monotonic() + timeout
    while time.monotonic() < deadline:
        if select.select([fd], [], [], 1)[0]:
            try:
                data = os.read(fd, 8192)
            except BlockingIOError:
                continue
            transcript.extend(data)
            if marker.encode() in transcript[start:]:
                return bytes(transcript[start:]).decode(errors="replace")
    raise TimeoutError(f"console did not produce {marker!r}: {bytes(transcript[-3000:])!r}")

def login():
    send("\r")
    expect("login:")
    send("rshimdebug\r")
    expect("Password:")
    send("rshim-disposable-test\r")
    expect("$ ")
    # Separate literals prevent the input echo from satisfying the assertion.
    send("printf '%s%s\\n' RSHIM_ AUTHENTICATED; cat /proc/sys/kernel/random/boot_id\r")
    output = expect("RSHIM_AUTHENTICATED\r\n")
    return output

try:
    login()
    send("printf '%s' RSHIM_BOARD_; cat /etc/rshim-board-identity\r")
    expect(f"RSHIM_BOARD_{args.identity}\r\n")
    # The UART can deliver one byte per read. Verify a diagnostic-sized output
    # remains complete instead of consuming a frame slot for each byte.
    send("python3 -c 'import os; data=\"\".join(\"UART_FRAGMENT_%04d_0123456789abcdef\\n\" % i for i in range(320)).encode(); [os.write(1,bytes([v])) for v in data]'; printf 'RSHIM_BURST_%s\\n' COMPLETE\r")
    output = expect("RSHIM_BURST_COMPLETE\r\n")
    fragmented_bytes = verify_fragmented_output(output)
    if args.disable_network:
        send("sudo systemctl mask --now ssh.service ssh.socket systemd-networkd.service systemd-networkd.socket; for p in /sys/class/net/*; do n=${p##*/}; [ \"$n\" = lo ] || sudo ip link set \"$n\" down; done; printf '%s%s\\n' RSHIM_ NETWORK_DISABLED\r")
        expect("RSHIM_NETWORK_DISABLED\r\n")
        send("ip -brief link; systemctl is-active ssh.service ssh.socket; printf '%s%s\\n' RSHIM_ SERIAL_STILL_WORKS\r")
        output = expect("RSHIM_SERIAL_STILL_WORKS\r\n")
        if "inactive" not in output or "DOWN" not in output:
            raise AssertionError(f"SSH/network disable evidence missing: {output!r}")
    if args.reboot:
        # Real guest reboot, then a fresh authenticated login on the same
        # /dev/rshim descriptor. No management network is needed.
        send("sudo reboot\r")
        expect("login:", 180)
        send("rshimdebug\r")
        expect("Password:")
        send("rshim-disposable-test\r")
        expect("$ ")
        send("printf '%s%s\\n' RSHIM_ REBOOT_LOGIN; cat /proc/sys/kernel/random/boot_id\r")
        expect("RSHIM_REBOOT_LOGIN\r\n")
    if args.rshim_reset:
        pathlib.Path(args.device).with_name("misc").write_text("SW_RESET 1\n")
        os.close(fd)
        fd = os.open(args.device, os.O_RDWR | os.O_NOCTTY | os.O_NONBLOCK)
        expect("login:", 180)
        send("rshimdebug\r")
        expect("Password:")
        send("rshim-disposable-test\r")
        expect("$ ")
        send("printf '%s%s\\n' RSHIM_ RESET_LOGIN; cat /proc/sys/kernel/random/boot_id\r")
        expect("RSHIM_RESET_LOGIN\r\n")
    if args.shutdown:
        send("sudo poweroff\r")
        misc = pathlib.Path(args.device).with_name("misc")
        deadline = time.monotonic() + 180
        while True:
            # Keep capturing actual UART shutdown output until the managed
            # lifecycle reports that the guest has powered off.
            while select.select([fd], [], [], 0)[0]:
                try:
                    data = os.read(fd, 8192)
                except BlockingIOError:
                    break
                if not data:
                    break
                transcript.extend(data)
            misc.write_text("DISPLAY_LEVEL 2\n")
            observation = misc.read_text()
            if "System Off" in observation:
                pathlib.Path("/tmp/rshim-power-off.txt").write_text(observation)
                break
            if time.monotonic() > deadline:
                raise TimeoutError("actual power off was not reported in RShim log")
            time.sleep(0.5)
    else:
        send("exit\r")
        expect("login:")
    print(json.dumps({"console": args.device, "authenticated": True,
                      "fragmented_output_bytes": fragmented_bytes,
                      "network_disabled": args.disable_network, "reboot_login": args.reboot, "rshim_reset_login": args.rshim_reset, "board": args.identity, "observed_power_off": args.shutdown}))
finally:
    os.close(fd)
    pathlib.Path(f"/tmp/rshim-console-{pathlib.Path(args.device).parent.name}.txt").write_bytes(transcript)
