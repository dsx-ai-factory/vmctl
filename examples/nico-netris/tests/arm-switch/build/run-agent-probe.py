#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run the staged x86 agent inside the ARM guest, checking actual apply state.

Requires the manually prepared lab fixture; this is not an image installer.
Credentials stay in the guest's root-only runtime configuration. The agent can
exit zero after an apply failure, so exit status alone is not acceptance.
"""
import argparse
import fcntl
import configparser
import json
import os
from pathlib import Path
import subprocess
import sys
import time
import yaml


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--dry', action='store_true')
    args = parser.parse_args()
    lock = open('/run/netris-arm-agent.lock', 'w')
    fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    configuration = Path('/root/netris-switch-probe.conf')
    config = configparser.ConfigParser()
    with configuration.open() as source:
        config.read_file(source)
    env = dict(os.environ)
    env.update(GODEBUG='asyncpreemptoff=1',
               FEX_ROOTFS='/opt/netris-x86-rootfs',
               PATH='/opt/netris/fex/usr/bin:/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin')
    command = ['/opt/netris/fex/usr/bin/FEX', '/opt/netris/bin/vxpd-nvue',
               '-c', str(configuration)]
    if args.dry:
        command.append('--dry')
    started = time.time_ns()
    result = subprocess.run(command, env=env, stdout=subprocess.PIPE,
                            stderr=subprocess.STDOUT, text=True, timeout=180)
    output = result.stdout
    for section in config.sections():
        for key, value in config[section].items():
            if value and any(word in key for word in ('auth', 'password', 'secret', 'token')):
                output = output.replace(value, '[redacted]')
    for line in output.splitlines():
        if line.startswith('time=') and 'msg=- set:' not in line:
            print(line)
    if result.returncode:
        raise RuntimeError(f'Agent process failed with exit {result.returncode}')
    generated_path = Path('/var/lib/vm-netris-switch/generated.json')
    if not generated_path.exists() or generated_path.stat().st_mtime_ns < started:
        raise RuntimeError('Agent did not produce fresh merged intent')
    if not args.dry:
        generated = json.loads(generated_path.read_text())
        applied = json.loads(Path('/var/lib/vm-netris-switch/applied.json').read_text())
        if generated != applied or 'nvueClient.ApplyConfig' in output:
            raise RuntimeError('Native apply did not complete; agent exit status alone was insufficient')
        subprocess.run(['systemctl', 'is-active', '--quiet', 'frr'], check=True)
        print('PASS: generated intent matches the applied lab projection; FRR is active')


if __name__ == '__main__':
    try:
        main()
    except (OSError, ValueError, RuntimeError, subprocess.SubprocessError) as error:
        print(f'Agent probe failed: {error}', file=sys.stderr)
        sys.exit(1)
