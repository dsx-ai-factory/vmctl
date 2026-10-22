#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Exercise the real character-device boot path; capture the resulting console."""
import hashlib
import fcntl
import json
import os
import pathlib
import select
import struct
import sys
import threading
import time

source = pathlib.Path(sys.argv[1])
with source.open('rb') as stream:
    digest = hashlib.file_digest(stream, 'sha256').hexdigest()
assert digest == '691173d8fa6926f79549683ce885347fdf0eee686b3eb54bd176af7b078bf8d1', digest
end = time.monotonic() + 90
while not pathlib.Path('/dev/rshim0/boot').exists():
    if time.monotonic() > end:
        raise TimeoutError('RShim boot device did not appear')
    time.sleep(0.2)
stop = threading.Event()
errors = []
transcript = bytearray()
def check_registers():
    # A successful CUSE write is not proof of delivery after a terminal MMIO
    # fault. Check the live register path before and during the large upload.
    operation = (3 << 30) | (12 << 16) | (ord('R') << 8)
    with open('/dev/rshim0/rshim', 'r+b', buffering=0) as registers:
        for offset, expected in ((0x110, 1), (0x500, 0)):
            request = bytearray(struct.pack('<IQ', (1 << 16) | offset, 0))
            fcntl.ioctl(registers, operation, request, True)
            actual = struct.unpack('<IQ', request)[1]
            if actual != expected:
                raise RuntimeError(f'RShim register {offset:#x}: expected {expected:#x}, got {actual:#x}')
def console():
    try:
        fd = os.open('/dev/rshim0/console', os.O_RDONLY | os.O_NONBLOCK | os.O_NOCTTY)
        try:
            with open('/tmp/rshim-boot-console.txt', 'wb', buffering=0) as log:
                while not stop.is_set():
                    if select.select([fd], [], [], 0.2)[0]:
                        try:
                            data = os.read(fd, 8192)
                        except BlockingIOError:
                            continue
                        if data:
                            log.write(data)
                            transcript.extend(data)
                        else:
                            time.sleep(0.1)
        finally:
            os.close(fd)
    except Exception as error:
        errors.append(error)
        stop.set()
reader = threading.Thread(target=console)
reader.start()
try:
    # Prove a malformed upload leaves this same attachment usable for retry.
    with open('/dev/rshim0/boot', 'wb', buffering=0) as rejected:
        rejected.write(bytes(8))
    misc = pathlib.Path('/dev/rshim0/misc')
    end = time.monotonic() + 30
    while True:
        misc.write_text('DISPLAY_LEVEL 2\n')
        if 'Boot failed: invalid BFB' in misc.read_text():
            print(json.dumps({'malformed_bfb_rejected': True}), flush=True)
            break
        if time.monotonic() > end:
            raise TimeoutError('malformed BFB was not reported as rejected')
        time.sleep(0.2)
    start = time.monotonic()
    count = 0
    next_progress = 64 << 20
    with source.open('rb') as image, open('/dev/rshim0/boot', 'wb', buffering=0) as boot:
        check_registers()
        transcript.clear()
        while data := image.read(65536):
            view = memoryview(data)
            while view:
                written = boot.write(view)
                if not written:
                    raise IOError('boot stream write made no progress')
                view = view[written:]
                count += written
            if count >= next_progress:
                check_registers()
                print(json.dumps({'uploaded_bytes': count, 'elapsed_seconds': round(time.monotonic()-start, 2)}), flush=True)
                next_progress += 64 << 20
    print(json.dumps({'upload_complete': count, 'elapsed_seconds': round(time.monotonic()-start, 2)}), flush=True)
    end = time.monotonic() + 180
    while time.monotonic() < end:
        if errors:
            raise errors[0]
        # This is the genuine BFB kernel, distinct from the fixture's base OS.
        if (b'Linux version' in transcript and b'bluefield' in transcript
                and b'Run /init as init process' in transcript
                and b'install-ubuntu.service' in transcript):
            time.sleep(15)
            if b'Kernel panic' in transcript or b'Initramfs unpacking failed' in transcript:
                raise RuntimeError('kernel/initramfs failed after handoff')
            print(json.dumps({'official_kernel_booted': True, 'initramfs_started': True}), flush=True)
            break
        time.sleep(0.5)
    else:
        raise TimeoutError('the official BFB kernel/initramfs did not start; inspect console artifacts')
finally:
    stop.set()
    reader.join()
if errors:
    raise errors[0]
