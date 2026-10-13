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
import textwrap
from pathlib import Path
workflow = Path(sys.argv[1]).read_text()
required_ci = (Path(sys.argv[1]).parent / 'ci.yml').read_text()
assert '  pull_request:\n' in required_ci
assert '  merge_group:\n' in required_ci
assert '  push:\n    branches:\n      - main\n' in required_ci
assert '  workflow_call:\n    secrets:\n      NGC_CLI_API_KEY:\n        required: false\n' in workflow
assert '  pull_request:\n' not in workflow
assert '  push:\n' not in workflow
assert '    uses: ./.github/workflows/l1-acceptance.yml\n' in required_ci
assert "    if: github.event_name != 'pull_request' && github.event_name != 'merge_group'\n" in workflow
matrix = workflow.split('  l1-compatibility:\n', 1)[1]
assert '    runs-on: ubuntu-latest\n' in matrix
assert '      group: nv-cpu-general\n' not in matrix
assert "needs.l1-image-build.result == 'success'" in matrix
assert "needs.l1-image-build.result == 'skipped'" in matrix
assert "github.event_name == 'pull_request' || github.event_name == 'merge_group'" in matrix
assert '      fail-fast: false\n' in matrix
assert "      VM_INTEGRATION_USE_LOCAL: ${{ (github.event_name == 'pull_request' || github.event_name == 'merge_group') && '1' || '0' }}" in matrix
assert "      - name: Build the L1 image under review\n        if: env.VM_INTEGRATION_USE_LOCAL == '1'\n        run: just --justfile integration/Justfile ci-build\n" in matrix
for name in ('Isolate Docker credentials', 'Validate runner configuration', 'Log in to NVCR'):
    assert f"      - name: {name}\n        if: env.VM_INTEGRATION_USE_LOCAL != '1'\n" in matrix

# Install all Go tools before discarding compiler outputs, and reclaim those
# outputs before checking capacity or starting any VM work.
ordered_steps = ('Prepare VM environment', 'Install compatibility result helper',
                 'Release Go build cache before VM work', 'Validate runner hardware',
                 'Build the L1 image under review', 'Run L1 host compatibility')
positions = [matrix.index(f'      - name: {name}\n') for name in ordered_steps]
assert positions == sorted(positions), positions
cleanup = matrix.split('      - name: Release Go build cache before VM work\n', 1)[1]
cleanup = cleanup.split('        run: |\n', 1)[1].split('\n      - name:', 1)[0]
cleanup = textwrap.dedent(cleanup)
result = subprocess.run(['bash', '-euo', 'pipefail', '-c',
                         'go() { printf "go %s\\n" "$*"; }\n'
                         'df() { printf "df %s\\n" "$*"; }\n' + cleanup],
                        env=dict(os.environ, GITHUB_WORKSPACE='/checkout', RUNNER_TEMP='/runner-temp'),
                        capture_output=True, text=True)
assert result.returncode == 0, result
assert result.stdout.splitlines() == [
    'df -h /checkout/integration /runner-temp', 'go clean -cache',
    'df -h /checkout/integration /runner-temp'], result.stdout

# Diagnose the same runner at each boundary, including failed L1 runs.
diagnostic_steps = ('Analyze storage before setup', 'Install Go',
                    'Prepare VM environment', 'Analyze storage after setup',
                    'Release Go build cache before VM work',
                    'Analyze storage after cache cleanup', 'Validate runner hardware',
                    'Build the L1 image under review', 'Analyze storage after image build',
                    'Run L1 host compatibility', 'Analyze storage after L1',
                    'Remove per-run state')
positions = [matrix.index(f'      - name: {name}\n') for name in diagnostic_steps]
assert positions == sorted(positions), positions
assert '      - name: Analyze storage after L1\n        if: always()\n' in matrix
analyzer = Path(sys.argv[1]).parents[2] / 'scripts/analyze-l1-storage.sh'
# Mock the bounded probes: exercise both successful and unavailable tools,
# without scanning the development host or contacting Docker.
for status in (0, 124, 127):
    result = subprocess.run(['bash', '-c',
        'timeout() { printf "probe %s\\n" "$*"; return "$PROBE_STATUS"; }; '
        'export -f timeout; bash "$1" fixture', 'test', str(analyzer)],
        env=dict(os.environ, GITHUB_WORKSPACE='/tmp', RUNNER_TEMP='/tmp',
                 PROBE_STATUS=str(status)), capture_output=True, text=True)
    assert result.returncode == 0, result
    assert 'probe 30s df -hT' in result.stdout, result.stdout
    assert 'probe 30s sudo -n du -x -B1 --max-depth=1 -- /usr' in result.stdout
    assert 'probe 30s docker system df' in result.stdout
    assert result.stdout.endswith('::endgroup::\n'), result.stdout
    assert ('Storage probe incomplete' in result.stderr) == bool(status), result.stderr

# Execute the actual storage check with separate workspace and temporary
# filesystems. Images and VM state are stored under integration, not RUNNER_TEMP.
hardware = matrix.split('      - name: Validate runner hardware\n', 1)[1]
storage = '          storage_bytes=' + hardware.split('          storage_bytes=', 1)[1]
storage = textwrap.dedent(storage.split('          command -v docker', 1)[0])
df_mock = '''df() {
  if [[ "${*: -1}" == "$GITHUB_WORKSPACE/integration" ]]; then
    available=$WORKSPACE_BYTES
  elif [[ "${*: -1}" == "$RUNNER_TEMP" ]]; then
    available=$TEMP_BYTES
  else
    printf 'unexpected storage path: %s\\n' "${*: -1}" >&2
    return 2
  fi
  printf 'Filesystem 1B-blocks Used Available Use%% Mounted\\n'
  printf 'fixture 99999999999 0 %s 0%% /fixture\\n' "$available"
}
'''
minimum = 10 * 1024**3
for label, workspace, temporary, expected in (
    ('small runner temp', 20 * 1024**3, 10483798016, 0),
    ('full workspace', minimum - 1, 20 * 1024**3, 1),
    ('exact minimum', minimum, 0, 0),
    ('invalid measurement', 'unknown', 20 * 1024**3, 1),
):
    result = subprocess.run(['bash', '-euo', 'pipefail', '-c', df_mock + storage],
                            env=dict(os.environ, GITHUB_WORKSPACE='/checkout',
                                     RUNNER_TEMP='/runner-temp', WORKSPACE_BYTES=str(workspace),
                                     TEMP_BYTES=str(temporary)), capture_output=True, text=True)
    assert result.returncode == expected, (label, result)
    if expected:
        assert result.stderr == (
            f'L1 compatibility requires 10 GiB available storage at /checkout/integration; observed {workspace} bytes.\n'
        ), (label, result.stderr)

for base in ('debian-13', 'ubuntu-22.04', 'ubuntu-24.04', 'ubuntu-26.04', 'rocky-10.2'):
    assert f'          - {base}\n' in matrix
    stack = (Path(sys.argv[1]).parents[2] / 'integration' / 'bases' / base / 'vm.yaml').read_text()
    assert '    cpus: 2\n' in stack
    assert '    memory_mib: 4096\n' in stack
assert '  group: l1-host-compatibility-${{ github.event.pull_request.number || github.ref }}\n' in workflow
assert "  cancel-in-progress: ${{ github.ref != 'refs/heads/main' }}\n" in workflow
step = workflow.split('      - name: Detect changed image inputs\n', 1)[1]
block = step.split('        run: |\n', 1)[1].split('\n      - name:', 1)[0]
script = '\n'.join(line[10:] for line in block.splitlines())
# Simulate diff results; this never invokes Git or changes a checkout.
preamble = 'git() { printf "called\\n" >> "$DIFF_TRACE"; return "$DIFF_STATUS"; }\n'
cases = [
    ('pull request', 'pull_request', 'refs/pull/257/merge', '', '1', False, False),
    ('merge queue', 'merge_group', 'refs/heads/gh-readonly-queue/main/test', '', '1', False, False),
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
gate = required_ci.split('  host-safe-and-static-checks:\n', 1)[1]
assert '    name: Host-safe and static checks\n' in gate
assert '    runs-on: ubuntu-latest\n' in gate
assert '    if: always()\n' in gate
assert '    needs:\n      - parallel-checks\n      - l1-host-checks\n' in gate
assert 'PARALLEL_CHECKS_RESULT: ${{ needs.parallel-checks.result }}' in gate
assert 'L1_CHECKS_RESULT: ${{ needs.l1-host-checks.result }}' in gate
gate_script = '\n'.join(line[10:] for line in gate.split('        run: |\n', 1)[1].splitlines())
for parallel_result in ('success', 'failure', 'cancelled', 'skipped'):
    for l1_result in ('success', 'failure', 'cancelled', 'skipped'):
        result = subprocess.run(['bash', '-euo', 'pipefail', '-c', gate_script],
                                env=dict(os.environ, PARALLEL_CHECKS_RESULT=parallel_result, L1_CHECKS_RESULT=l1_result),
                                capture_output=True, text=True)
        successful = parallel_result == l1_result == 'success'
        assert result.returncode == (0 if successful else 1), (parallel_result, l1_result, result)
        expected = '' if successful else (
            'One or more required checks did not complete successfully\n'
            f'  parallel checks result: {parallel_result}\n'
            f'  L1 host checks result: {l1_result}\n'
            '  hint: inspect failed or skipped checks before merging\n')
        assert result.stderr == expected, (parallel_result, l1_result, result.stderr)
        assert result.stdout == '', result.stdout
print('The existing Required CI gate requires static and L1 checks to succeed.')
print('Every PR and merge queue runs all five L1 hosts on GitHub-hosted runners; only main publishes images.')
PY
