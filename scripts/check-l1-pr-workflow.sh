#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
readonly SCRIPT_DIR="$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")" && pwd)"
python3 - "$SCRIPT_DIR/../.github/workflows/l1-acceptance.yml" <<'PY'
import os
import subprocess
import sys
import tempfile
from pathlib import Path
workflow = Path(sys.argv[1]).read_text()
assert 'on:\n  pull_request:\n  push:\n    branches:\n      - main\n' in workflow
assert '  group: l1-host-compatibility-${{ github.event.pull_request.number || github.ref }}\n' in workflow
assert "  cancel-in-progress: ${{ github.ref != 'refs/heads/main' }}\n" in workflow
step = workflow.split('      - name: Detect changed image inputs\n', 1)[1]
block = step.split('        run: |\n', 1)[1].split('\n      - name:', 1)[0]
script = '\n'.join(line[10:] for line in block.splitlines())
# Simulate diff results; this never invokes Git or changes a checkout.
preamble = 'git() { printf "called\\n" >> "$DIFF_TRACE"; return "$DIFF_STATUS"; }\n'
cases = [
    ('pull request', 'pull_request', 'refs/pull/257/merge', '', '1', False, False),
    ('branch push', 'push', 'refs/heads/fix/test', 'before', '1', False, False),
    ('new branch push', 'push', 'refs/heads/fix/new', '000000', '1', False, False),
    ('main changed', 'push', 'refs/heads/main', 'before', '1', True, True),
    ('main unchanged', 'push', 'refs/heads/main', 'before', '0', False, True),
    ('new main', 'push', 'refs/heads/main', '000000', '0', True, False),
    ('manual branch', 'workflow_dispatch', 'refs/heads/fix/test', '', '1', False, False),
    ('manual main', 'workflow_dispatch', 'refs/heads/main', '', '1', False, False),
    ('scheduled', 'schedule', 'refs/heads/main', '', '1', False, False),
]
with tempfile.TemporaryDirectory() as directory:
    for label, event, ref, before, diff, rebuild, called in cases:
        output = Path(directory) / 'output'
        trace = Path(directory) / 'trace'
        output.write_text('')
        trace.write_text('')
        env = dict(os.environ, EVENT_NAME=event, GITHUB_REF=ref, BEFORE_SHA=before,
                   GITHUB_SHA='after', GITHUB_OUTPUT=str(output), DIFF_TRACE=str(trace),
                   DIFF_STATUS=diff)
        subprocess.run(['bash', '-c', preamble + script], env=env, check=True)
        assert output.read_text() == f'rebuild={str(rebuild).lower()}\n', label
        assert bool(trace.read_text()) == called, label
print('L1 runs on every pull request and main; only main publishes images; PR concurrency is isolated.')
PY
