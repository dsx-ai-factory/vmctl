#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Measure real DOCA representor enumeration; never creates ports or flows."""
import argparse
import ctypes as C
import json
import math
import os
import resource
import sys
import time
from contextlib import ExitStack


class Doca:
    def __init__(self, library):
        self.lib = C.CDLL(library)
        ptr = C.c_void_p
        signatures = {
            'doca_devinfo_create_list': [C.POINTER(ptr), C.POINTER(C.c_uint32)],
            'doca_devinfo_destroy_list': [ptr],
            'doca_devinfo_is_equal_pci_addr': [ptr, C.c_char_p, C.POINTER(C.c_uint8)],
            'doca_dev_open': [ptr, C.POINTER(ptr)],
            'doca_dev_close': [ptr],
            'doca_devinfo_rep_create_list': [ptr, C.c_int, C.POINTER(ptr), C.POINTER(C.c_uint32)],
            'doca_devinfo_rep_destroy_list': [ptr],
        }
        for name, args in signatures.items():
            fn = getattr(self.lib, name)
            fn.argtypes, fn.restype = args, C.c_int
        self.lib.doca_error_get_descr.argtypes = [C.c_int]
        self.lib.doca_error_get_descr.restype = C.c_char_p

    def call(self, name, *args):
        code = getattr(self.lib, name)(*args)
        if code:
            detail = self.lib.doca_error_get_descr(code)
            raise RuntimeError(f'{name}: DOCA error {code}: {detail.decode() if detail else "no description"}')

    def open(self, pci, stack):
        devices, count = C.c_void_p(), C.c_uint32()
        self.call('doca_devinfo_create_list', C.byref(devices), C.byref(count))
        with ExitStack() as local:
            local.callback(self.call, 'doca_devinfo_destroy_list', devices)
            entries = C.cast(devices, C.POINTER(C.c_void_p))
            for i in range(count.value):
                equal = C.c_uint8()
                self.call('doca_devinfo_is_equal_pci_addr', entries[i], pci.encode(), C.byref(equal))
                if equal.value:
                    device = C.c_void_p()
                    self.call('doca_dev_open', entries[i], C.byref(device))
                    stack.callback(self.call, 'doca_dev_close', device)
                    return device
        raise RuntimeError(f'No DOCA device matches PCI address {pci}')

    def create(self, device, rep_filter):
        entries, count = C.c_void_p(), C.c_uint32()
        self.call('doca_devinfo_rep_create_list', device, rep_filter, C.byref(entries), C.byref(count))
        return entries, count.value

    def destroy(self, entries):
        self.call('doca_devinfo_rep_destroy_list', entries)


def stamp():
    usage = resource.getrusage(resource.RUSAGE_SELF)
    return time.perf_counter_ns(), usage.ru_utime, usage.ru_stime


def delta(start, end):
    return {'wall_ms': (end[0] - start[0]) / 1e6,
            'user_ms': (end[1] - start[1]) * 1000,
            'system_ms': (end[2] - start[2]) * 1000}


def measure(api, device, rep_filter, minimum, iterations):
    samples = []
    expected = None
    for i in range(iterations):
        start = stamp()
        entries, count = api.create(device, rep_filter)
        created = stamp()
        try:
            if count < minimum:
                raise RuntimeError(f'Insufficient scale: expected at least {minimum} representors; got {count}')
            if expected is not None and count != expected:
                raise RuntimeError(f'Topology changed during benchmark: expected {expected} representors; got {count}')
            expected = count
        finally:
            cleanup_start = stamp()
            api.destroy(entries)
        end = stamp()
        samples.append({'iteration': i, 'representors': count,
                        'create': delta(start, created), 'destroy': delta(cleanup_start, end)})
    return samples


def summarize(samples):
    result = {}
    for phase in ('create', 'destroy'):
        values = sorted(s[phase]['wall_ms'] for s in samples)
        result[phase] = {
            'total_wall_ms': sum(values), 'mean_wall_ms': sum(values) / len(values),
            'p50_wall_ms': values[math.ceil(len(values) * .5) - 1],
            'p95_wall_ms': values[math.ceil(len(values) * .95) - 1],
            'max_wall_ms': values[-1],
            'total_user_ms': sum(s[phase]['user_ms'] for s in samples),
            'total_system_ms': sum(s[phase]['system_ms'] for s in samples),
        }
    return result


def positive(value):
    number = int(value)
    if number < 1:
        raise argparse.ArgumentTypeError('must be at least 1')
    return number


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--library', required=True, help='matching DOCA shared library exporting the device API')
    parser.add_argument('--pci', required=True, help='local PF PCI address, e.g. 0000:03:00.0')
    parser.add_argument('--iterations', type=positive, default=95)
    parser.add_argument('--min-representors', type=positive, default=64)
    parser.add_argument('--filter', choices=['net', 'all'], default='net')
    args = parser.parse_args()
    api = Doca(args.library)
    with ExitStack() as stack:
        device = api.open(args.pci, stack)
        samples = measure(api, device, 2 if args.filter == 'net' else 0,
                          args.min_representors, args.iterations)
    print(json.dumps({'schema_version': 1, 'pid': os.getpid(), 'configuration': vars(args),
                      'kernel': os.uname().release, 'architecture': os.uname().machine,
                      'first_create_ms': samples[0]['create']['wall_ms'],
                      'summary': summarize(samples), 'samples': samples}, indent=2))


if __name__ == '__main__':
    try:
        main()
    except (OSError, AttributeError, RuntimeError) as exc:
        print(f'DOCA discovery benchmark failed\n  system error: {exc}', file=sys.stderr)
        sys.exit(1)
