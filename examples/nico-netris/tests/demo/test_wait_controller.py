#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Exercise the waiter's OnDelete pod replacement against fake guest commands."""
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest

SCRIPT = Path(__file__).resolve().parents[1] / 'arista-enrollment/wait-controller.sh'


class WaitTests(unittest.TestCase):
    def exercise(self, probe, rounds=1, ready=False):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            commands = {
                'kubectl': '#!/bin/sh\necho "$*" >> "$CALLS"\ncase "$*" in *"get pod"*) echo "$POD";; esac\n',
                'python3': '#!/bin/sh\ncase "$1" in */emulation-probes.py) echo patched >> \"$PATCHES\"; exit 0;; esac\nexec "$PYTHON" "$@"\n',
                'systemctl': '#!/bin/sh\necho check >> "$CHECKS"\n[ "$(wc -l < "$CHECKS")" -ge "$ROUNDS" ]\n',
                'sleep': '#!/bin/sh\nexit 0\n',
            }
            for name, content in commands.items():
                path = root / name
                path.write_text(content)
                path.chmod(0o755)
            import json
            env = dict(os.environ, PATH=f'{root}:' + os.environ['PATH'],
                       PYTHON=sys.executable, CALLS=str(root / 'calls'),
                       PATCHES=str(root / 'patches'), CHECKS=str(root / 'checks'), ROUNDS=str(rounds),
                       POD=json.dumps({'spec': {'containers': [probe]}}))
            script = root / 'wait.sh'
            source = SCRIPT.read_text()
            if ready:
                marker = root / 'installed'
                marker.touch()
                checker = root / 'ready.sh'
                checker.write_text('#!/bin/sh\nexit 0\n')
                checker.chmod(0o755)
                source = source.replace('/var/lib/netris-bootstrap/installed', str(marker))
                source = source.replace('/usr/local/libexec/netris/ready.sh', str(checker))
            script.write_text(source)
            result = subprocess.run(['bash', str(script)], env=env, capture_output=True, timeout=5)
            self.assertEqual(result.returncode, 1)  # fake bootstrap failure terminates the waiter
            return (root / 'calls').read_text(), (root / 'patches').read_text()

    def test_new_chart_waits_for_generic_readiness_without_graphite(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            release = root / 'release.json'
            release.write_text('{"controller":"4.18.0"}')
            installed = root / 'installed'
            installed.touch()
            checker = root / 'ready.sh'
            checker.write_text('#!/bin/sh\nexit 0\n')
            checker.chmod(0o755)
            source = SCRIPT.read_text().replace('/usr/local/libexec/netris/cache/release.json', str(release))
            source = source.replace('/var/lib/netris-bootstrap/installed', str(installed))
            source = source.replace('/usr/local/libexec/netris/ready.sh', str(checker))
            result = subprocess.run(['bash', '-c', source], capture_output=True, text=True, timeout=5)
            self.assertEqual(result.returncode, 0, result.stderr)
            self.assertIn('readiness passed', result.stdout)

    def test_old_pod_is_replaced(self):
        self.assertIn('delete pod netris-controller-graphite-0', self.exercise({})[0])

    def test_api_readiness_cannot_hide_stale_graphite_pod(self):
        self.assertIn('delete pod', self.exercise({}, ready=True)[0])

    def test_helm_reset_is_checked_again(self):
        calls, patches = self.exercise({}, rounds=2)
        self.assertEqual(patches.count('patched'), 2)
        self.assertEqual(calls.count('delete pod'), 2)

    def test_already_patched_pod_is_preserved(self):
        self.assertNotIn('delete pod', self.exercise({'startupProbe': {'httpGet': {'path': '/'}}})[0])


if __name__ == '__main__':
    unittest.main()
