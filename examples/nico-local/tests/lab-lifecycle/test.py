#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import os
import json
from pathlib import Path
import shutil
import subprocess
import tempfile
import time
import unittest

EXAMPLE = Path(__file__).resolve().parents[2]


def executable(path, contents):
    path.write_text(contents)
    path.chmod(0o755)


class LabLifecycle(unittest.TestCase):
    def test_e2e_retains_lab_after_success_and_failure(self):
        for status in (0, 1):
            with self.subTest(status=status), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                shutil.copy2(EXAMPLE / 'test.sh', root)
                shutil.copy2(EXAMPLE / 'progress.sh', root)
                executable(root / 'run.sh', f'#!/bin/sh\nexit {status}\n')
                for name in ('verify.sh', 'verify-firmware.sh', 'verify-dpf.sh',
                             'verify-flint.sh', 'verify-installer-media.sh',
                             'verify-power-control.sh', 'verify-tenant.sh',
                             'verify-control-plane-restart.sh'):
                    executable(root / name, '#!/bin/sh\nexit 0\n')
                executable(root / 'down.sh', '#!/bin/sh\ntouch "$(dirname "$0")/removed"\n')
                executable(root / 'vm', '#!/bin/sh\necho fixture-image\n')
                env = dict(os.environ, VM_BIN=str(root / 'vm'))
                env.pop('NICO_LOCAL_KEEP', None)
                result = subprocess.run(['sh', str(root / 'test.sh')], env=env,
                                        capture_output=True, text=True, timeout=10)
                self.assertEqual(result.returncode, status, result.stderr)
                self.assertFalse((root / 'removed').exists(), 'E2E removed the lab')

    def test_restart_probe_cannot_block_past_deadline(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            executable(root / 'vm', '''#!/bin/sh
case "$1" in stop|start) exit 0;; esac
case "$*" in *-fingerprint*) echo certificate; exit 0;; esac
exec sleep 30
''')
            env = dict(os.environ, VM_BIN=str(root / 'vm'), NICO_LOCAL_RESTART_WAIT_SECONDS='1')
            start = time.monotonic()
            result = subprocess.run(['sh', str(EXAMPLE / 'verify-control-plane-restart.sh')],
                                    env=env, capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 1)
            self.assertIn('did not recover within 1s', result.stderr)
            self.assertLess(time.monotonic() - start, 8)

    def test_tenant_interruption_cleans_up_once_and_exits(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            for name in ('verify-tenant.sh', 'hbn-observations.sh'):
                shutil.copy2(EXAMPLE / name, root)
            # No live guests: reach the address wait using fixture entry points.
            (root / 'topology.sh').write_text('host_numbers=""\n')
            executable(root / 'verify-arm-ipxe.sh', '#!/bin/sh\nexit 0\n')
            executable(root / 'guest-dpu-kubectl.sh', '#!/bin/sh\necho \'{"items":[]}\'\n')
            executable(root / 'vm', '''#!/usr/bin/env python3
import os, pathlib, signal, sys, time, json
root = pathlib.Path(__file__).parent
with (root / 'calls').open('a') as log: log.write(json.dumps(sys.argv[1:]) + '\\n')
if 'stop' in sys.argv: sys.exit(0)
while not (root / 'pid').exists(): time.sleep(.01)
os.kill(int((root / 'pid').read_text()), signal.SIGTERM)
''')
            process = subprocess.Popen(['bash', str(root / 'verify-tenant.sh')],
                                       env=dict(os.environ, VM_BIN=str(root / 'vm')),
                                       stdout=subprocess.PIPE, stderr=subprocess.PIPE, text=True)
            (root / 'pid').write_text(str(process.pid))
            try:
                output, error = process.communicate(timeout=10)
            except subprocess.TimeoutExpired:
                process.kill()
                process.communicate()
                self.fail('tenant verifier continued after SIGTERM')
            self.assertEqual(process.returncode, 143, error)
            calls = [' '.join(json.loads(line)) for line in (root / 'calls').read_text().splitlines()]
            self.assertEqual(sum('systemctl stop' in line for line in calls), 2)
            self.assertEqual(len(calls), 3, calls)
            self.assertNotIn('passed', output)


if __name__ == '__main__':
    unittest.main()
