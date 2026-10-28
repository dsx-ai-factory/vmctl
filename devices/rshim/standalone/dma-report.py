#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Require real DMA delivery and BFB boot before comparing upload timings."""
import argparse
import json
import math
from pathlib import Path
import re


def upload_result(log):
    records = []
    for line in log.splitlines():
        try:
            record = json.loads(line)
        except json.JSONDecodeError:
            continue
        if isinstance(record, dict):
            records.append(record)
    uploads = [record for record in records if 'upload_complete' in record]
    if len(uploads) != 1:
        raise ValueError('expected exactly one completed BFB upload')
    upload = uploads[0]
    size, elapsed = upload['upload_complete'], upload.get('elapsed_seconds')
    if (type(size) is not int or size <= 0 or type(elapsed) not in (int, float)
            or not math.isfinite(elapsed) or elapsed <= 0):
        raise ValueError('upload size and elapsed time must be positive and finite')
    if not any(record.get('malformed_bfb_rejected') is True for record in records):
        raise ValueError('malformed BFB rejection was not observed')
    if not any(record.get('official_kernel_booted') is True
               and record.get('initramfs_started') is True for record in records):
        raise ValueError('official BFB kernel and initramfs boot were not observed')
    return size, elapsed


def transfer_closes(daemon_log):
    return re.findall(
        r'vmctl-dma boot-close mode=(\w+) chunks=(\d+) bytes=(\d+) error=(-?\d+)',
        daemon_log)


def compare(fifo_log, dma_log, daemon_log, fifo_daemon_log):
    fifo_size, fifo_time = upload_result(fifo_log)
    dma_size, dma_time = upload_result(dma_log)
    if fifo_size != dma_size:
        raise ValueError('FIFO and DMA runs transferred different BFB sizes')
    # boot.py opens twice: one rejected BFB, then the complete stock BFB.
    # FIFO counters intentionally count DMA work only and must remain zero.
    fifo_closes = transfer_closes(fifo_daemon_log)
    if fifo_closes != [('fifo', '0', '0', '0')] * 2:
        raise ValueError('FIFO baseline did not report two successful FIFO transfers')
    closes = transfer_closes(daemon_log)
    if any(mode == 'failed' or int(error) != 0 for mode, _, _, error in closes):
        raise ValueError('daemon reported a failed boot transfer')
    expected_bytes = (dma_size + 7) & ~7
    matching = [(int(chunks), int(size)) for mode, chunks, size, error in closes
                if mode == 'dma' and int(size) == expected_bytes and int(error) == 0]
    if len(matching) != 1 or matching[0][0] <= 0:
        raise ValueError('expected one successful DMA transfer of the complete BFB')
    return {
        'bytes': dma_size,
        'fifo_seconds': fifo_time,
        'dma_seconds': dma_time,
        'speedup': round(fifo_time / dma_time, 3),
        'dma_chunks': matching[0][0],
        'fifo_mib_per_second': round(fifo_size / fifo_time / (1 << 20), 3),
        'dma_mib_per_second': round(dma_size / dma_time / (1 << 20), 3),
        'official_kernel_and_initramfs_booted': True,
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('artifacts', type=Path)
    args = parser.parse_args()
    try:
        result = compare((args.artifacts / 'fifo-boot.log').read_text(),
                         (args.artifacts / 'dma-boot.log').read_text(),
                         (args.artifacts / 'dma-daemon.log').read_text(),
                         (args.artifacts / 'fifo-daemon.log').read_text())
    except (OSError, ValueError) as error:
        parser.exit(1, f'RShim DMA acceptance failed: {error}\n')
    print(json.dumps(result, indent=2))


if __name__ == '__main__':
    main()
