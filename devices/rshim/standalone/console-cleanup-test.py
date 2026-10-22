#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import os
import pathlib
import subprocess
import tempfile
import unittest


class CleanupTest(unittest.TestCase):
    def test_stopped_machine_without_runtime_keeps_cleanup_and_original_failure(self):
        with tempfile.TemporaryDirectory() as root:
            path = pathlib.Path(root)
            vm = path / 'vm'
            vm.write_text('''#!/bin/sh
printf '%s\\n' "$*" >>"$TEST_COMMANDS"
case "$1 $2" in
  'stack up') exit 42 ;;
  inspect*) printf '{"state":"stopped"}\\n' ;;
esac
''')
            vm.chmod(0o755)
            commands = path / 'commands'
            result = subprocess.run(
                ['bash', str(pathlib.Path(__file__).with_name('console-test.sh')), str(path / 'artifacts')],
                env={**os.environ, 'PATH': root + os.pathsep + os.environ['PATH'],
                     'TEST_COMMANDS': str(commands)}, capture_output=True, text=True, timeout=10)
            self.assertEqual(result.returncode, 42, result.stderr)
            self.assertNotIn('Traceback', result.stderr)
            self.assertNotIn('Could not collect', result.stderr)
            self.assertIn('stack down --force', commands.read_text())


if __name__ == '__main__':
    unittest.main()
