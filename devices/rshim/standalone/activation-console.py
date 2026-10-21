#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Capture installation and check the installed OS through one console lease.

Run inside the disposable host guest. The public account is created exclusively
by virtio-install.cfg; no SSH connection to the installed DPU is used.
"""
import os
import pathlib
import re
import select
import sys
import time


def marker_pattern(marker):
    # Bash can insert bracketed-paste controls followed by CR between the
    # echoed command and its output. Accept actual UART line boundaries.
    return rb'[\r\n]' + re.escape(marker.encode()) + rb'[\r\n]'


def main():
    console = pathlib.Path(sys.argv[1])
    capture = pathlib.Path('/tmp/rshim-activation-console.txt')
    resume = '--resume' in sys.argv[2:]
    transcript = bytearray(capture.read_bytes() if resume else b'')
    # Stock RShim enforces exclusive open. One read/write descriptor owns both
    # capture and login for the whole test, including the guest's disk reboot.
    fd = os.open(console, os.O_RDWR | os.O_NOCTTY | os.O_NONBLOCK)
    recording = capture.open('ab' if resume else 'wb', buffering=0)
    deadline = time.monotonic() + 2100
    offset = 0

    def wait_for(pattern):
        nonlocal offset
        while time.monotonic() < deadline:
            text = transcript[offset:]
            match = re.search(pattern, text)
            if match:
                offset += match.end()
                return text[:match.end()]
            if select.select([fd], [], [], 1)[0]:
                try:
                    data = os.read(fd, 65536)
                except BlockingIOError:
                    continue
                if not data:
                    raise EOFError('RShim console closed before installed login')
                transcript.extend(data)
                recording.write(data)
        raise TimeoutError(f'installed console did not produce {pattern!r}')

    def send(text):
        data = text.encode()
        while data:
            if time.monotonic() >= deadline:
                raise TimeoutError('RShim console input blocked')
            if select.select([], [fd], [], 1)[1]:
                try:
                    count = os.write(fd, data)
                except BlockingIOError:
                    continue
                if count <= 0:
                    raise OSError('console write made no progress')
                data = data[count:]

    wait_for(rb'RSHIM_STOCK_OS_FILES_INSTALLED')
    if resume:
        # Previously captured prompts do not describe the current login state.
        offset = len(transcript)
        send('\r')
    wait_for(rb'login: ')
    send('rshimdebug\n')
    wait_for(rb'Password: ')
    send('rshim-disposable-test\n')
    wait_for(rb'\$ ')
    # Split the success marker so the terminal echo cannot satisfy the check.
    # Validate the actual root disk, installed distribution and kernel first.
    send("sudo -n bash -ec 'test \"$(findmnt -no SOURCE /)\" = /dev/vda2; "
         "source /etc/os-release; test \"$VERSION_ID\" = 24.04; "
         "test \"$(uname -r)\" = 6.8.0-1022-bluefield-64k; "
         "test \"$(cat /etc/rshim-board-identity)\" = a; "
         "systemctl stop ssh.socket ssh.service; "
         "for path in /sys/class/net/*; do name=${path##*/}; "
         "if test \"$name\" != lo; then ip link set dev \"$name\" down; fi; done; "
         "printf \"RSHIM_INSTALLED_%s\\n\" SERIAL_LOGIN_PASSED'\n")
    output = wait_for(marker_pattern('RSHIM_INSTALLED_SERIAL_LOGIN_PASSED'))
    sys.stdout.buffer.write(output)
    send("printf 'RSHIM_SERIAL_%s\\n' AFTER_NETWORK_DOWN\n")
    sys.stdout.buffer.write(wait_for(marker_pattern('RSHIM_SERIAL_AFTER_NETWORK_DOWN')))
    print('Installed DPU login succeeded with SSH and network interfaces disabled.')
    recording.close()
    os.close(fd)


if __name__ == '__main__':
    main()
