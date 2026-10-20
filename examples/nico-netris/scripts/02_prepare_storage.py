#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Initialize the demo data disk, storage network and persistent NFS export."""
import argparse
from pathlib import Path
from common import HERE, check_client, entry, guest


def payload():
    network = (HERE / 'nfs-storage/build/configure-network.py').read_text()
    storage = Path(__file__).with_name('storage_guest.py').read_text()
    return (storage + '\nuuid = prepare_volume()\n' +
            'exec(compile(' + repr(network) + ", 'configure-network.py', 'exec'), " +
            "{'__name__': '__main__'})\nconfigure_export(uuid)\n")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--storage-vm', default='nico-netris-demo-storage')
    args = parser.parse_args()
    check_client()
    print(guest(args.storage_vm, ['python3', '-'], input=payload()), end='')


if __name__ == '__main__':
    entry(main)
