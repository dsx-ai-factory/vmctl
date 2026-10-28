#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Reject misleading DMA benchmark reports, including silent FIFO fallback."""
import importlib.util
import json
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('report', Path(__file__).with_name('dma-report.py'))
report = importlib.util.module_from_spec(spec)
spec.loader.exec_module(report)
FIFO_JOURNAL = 'vmctl-dma boot-close mode=fifo chunks=0 bytes=0 error=0\n' * 2


def log(size=1024, seconds=1, booted=True):
    records = [{'malformed_bfb_rejected': True},
               {'upload_complete': size, 'elapsed_seconds': seconds}]
    if booted:
        records.append({'official_kernel_booted': True, 'initramfs_started': True})
    return '\n'.join(json.dumps(record) for record in records)


class ReportTest(unittest.TestCase):
    def test_measured_comparison_and_padded_tail(self):
        journal = ('vmctl-dma boot-close mode=dma chunks=1 bytes=8 error=0\n'
                   'vmctl-dma boot-close mode=dma chunks=2 bytes=1032 error=0\n')
        result = report.compare(log(1025, 10), log(1025, 2), journal, FIFO_JOURNAL)
        self.assertEqual(result['speedup'], 5)
        self.assertEqual(result['bytes'], 1025)
        self.assertEqual(result['dma_chunks'], 2)

    def test_refuses_silent_fallback_partial_failed_or_ambiguous_transfer(self):
        for journal in (
                'vmctl-dma enabled max_chunk=1048576',
                'vmctl-dma boot-close mode=fifo chunks=0 bytes=0 error=0',
                'vmctl-dma boot-close mode=dma chunks=1 bytes=512 error=0',
                'vmctl-dma boot-close mode=failed chunks=2 bytes=1024 error=-5',
                'vmctl-dma boot-close mode=dma chunks=0 bytes=1024 error=0',
                'vmctl-dma boot-close mode=dma chunks=2 bytes=1024 error=0\n' * 2):
            with self.subTest(journal=journal), self.assertRaises(ValueError):
                report.compare(log(), log(), journal, FIFO_JOURNAL)

    def test_refuses_unverified_fifo_baseline(self):
        dma_journal = 'vmctl-dma boot-close mode=dma chunks=2 bytes=1024 error=0'
        for journal in ('', dma_journal, FIFO_JOURNAL.splitlines()[0],
                        FIFO_JOURNAL.replace('error=0', 'error=-5'),
                        FIFO_JOURNAL.replace('chunks=0', 'chunks=1')):
            with self.subTest(journal=journal), self.assertRaises(ValueError):
                report.compare(log(), log(), dma_journal, journal)

    def test_requires_successful_boot_and_same_input_size(self):
        journal = 'vmctl-dma boot-close mode=dma chunks=2 bytes=1024 error=0'
        for fifo, dma in ((log(booted=False), log()), (log(), log(booted=False)),
                          (log(2048), log()), (log() + '\n' + log(), log())):
            with self.subTest(fifo=fifo, dma=dma), self.assertRaises(ValueError):
                report.compare(fifo, dma, journal, FIFO_JOURNAL)

    def test_rejects_invalid_measurements(self):
        for size, seconds in ((0, 1), (-1, 1), (True, 1), (1, 0), (1, -1),
                              (1, float('nan')), (1, float('inf')), (1, '1')):
            with self.subTest(size=size, seconds=seconds), self.assertRaises(ValueError):
                report.upload_result(log(size, seconds))


if __name__ == '__main__':
    unittest.main()
