#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Soft-reset an unresponsive DPU OVS forwarding process without removing its database."""
import argparse
from common import check_client, entry, guest

PAYLOAD = '''import subprocess, time
subprocess.run(['systemctl', 'restart', 'ovs-vswitchd.service'], check=True, timeout=330)
deadline = time.monotonic() + 300
while True:
    result = subprocess.run(['timeout', '15', 'ovs-ofctl', '-O', 'OpenFlow15', 'show', 'br-sfc'],
                            capture_output=True, text=True, timeout=20)
    if result.returncode == 0:
        print('DPU OVS OpenFlow control connection is healthy')
        break
    if time.monotonic() >= deadline:
        raise RuntimeError('DPU OVS control connection did not recover: ' + result.stderr[-500:])
    print('Waiting for OVS OpenFlow control connection after restart', flush=True)
    time.sleep(5)
'''


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--dpu-vm', action='append', help='Repeat for affected DPUs; defaults to both demo DPUs')
    args = parser.parse_args()
    check_client()
    for machine in args.dpu_vm or ['nico-netris-demo-dpu-1', 'nico-netris-demo-dpu-2']:
        print('Restarting OVS forwarding process on ' + machine, flush=True)
        print(guest(machine, ['python3', '-'], input=PAYLOAD, timeout=700), end='', flush=True)


if __name__ == '__main__':
    entry(main)
