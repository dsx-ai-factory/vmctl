#!/usr/bin/python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run the vendor monitoring process with credentials redacted from logs."""
import configparser
import os
from pathlib import Path
import subprocess
import sys

config = configparser.ConfigParser()
config.read('/root/netris-switch-probe.conf')
values = [v for section in config.sections() for k, v in config[section].items()
          if v and any(word in k for word in ('auth', 'password', 'secret', 'token'))]
env = dict(os.environ, GODEBUG='asyncpreemptoff=1', FEX_ROOTFS='/opt/netris-x86-rootfs',
           PATH='/opt/netris/fex/usr/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin')
process = subprocess.Popen(['/opt/netris/fex/usr/bin/FEX', '/opt/netris/bin/telescope',
                            '--config', '/root/netris-switch-probe.conf',
                            '--plugins', '/opt/netris/etc/arm-monitor.ini'],
                           env=env, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
try:
    for line in process.stdout:
        for value in values:
            line = line.replace(value, '[redacted]')
        print(line, end='', flush=True)
    sys.exit(process.wait())
finally:
    if process.poll() is None:
        process.terminate()
        try:
            process.wait(timeout=5)
        except subprocess.TimeoutExpired:
            process.kill()
            process.wait()
