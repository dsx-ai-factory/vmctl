#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Require each explicitly selected upstream case to pass exactly once."""
import json
import pathlib
import sys

reports = json.loads(pathlib.Path(sys.argv[1]).read_text())
expected = set(sys.argv[2].split('|'))
actual = {}
for report in reports:
    if not report['SuiteSucceeded']:
        raise RuntimeError(f"upstream suite failed: {report.get('SpecialSuiteFailureReasons')}")
    for spec in report['SpecReports']:
        # Ginkgo reports skipped leaves from other contexts too. A matching
        # name there is neither an executed duplicate nor evidence of a pass.
        # If every match is skipped, the required name remains missing below.
        if spec['State'] == 'skipped':
            continue
        name = spec['LeafNodeText']
        if name in expected:
            if name in actual:
                raise RuntimeError(f'duplicate selected test: {name}')
            actual[name] = spec['State']
if set(actual) != expected or any(state != 'passed' for state in actual.values()):
    raise RuntimeError(f'expected passing cases {sorted(expected)}; observed {actual}')
print(f'Confirmed {len(actual)} upstream cases passed without skips.')
