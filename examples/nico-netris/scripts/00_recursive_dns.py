#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Apply the maintained recursive DNS startup fix to a retained controller."""
import argparse
from common import HERE, check_client, entry, guest


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--nico-vm', default='nico-netris-demo-nico')
    args = parser.parse_args()
    check_client()
    source = (HERE.parent / 'nico-local/configure-controller.py').read_text()
    payload = "exec(compile(" + repr(source) + ", 'configure-controller.py', 'exec'), globals())\n"
    payload = "__name__ = 'startup'\n" + payload
    payload += "base = ['/snap/bin/microk8s', 'kubectl', '--request-timeout=30s']\n"
    payload += "server = json.loads(kubernetes(base + ['-n', 'kube-system', 'get', 'service', 'kube-dns', '-o', 'json'], capture_output=True).stdout)['spec']['clusterIP']\n"
    payload += "configure_recursive_dns(base, server)\nprint('Recursive DNS configured through ' + server)\n"
    print(guest(args.nico_vm, ['python3', '-'], input=payload, timeout=900), end='')


if __name__ == '__main__':
    entry(main)
