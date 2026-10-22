#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json
import os
import pathlib
import subprocess
import tempfile
import unittest

HERE = pathlib.Path(__file__).parent


class InstalledBaselineTest(unittest.TestCase):
    def test_both_boards_must_finish_cloud_init_and_failures_propagate(self):
        for failed in ('', 'rshim-dpf-host-1', 'rshim-dpf-host-2'):
            with self.subTest(failed=failed), tempfile.TemporaryDirectory() as tmp:
                root = pathlib.Path(tmp)
                vm = root / 'vm'
                vm.write_text('''#!/usr/bin/env python3
import json, os, pathlib, sys
args=sys.argv[1:]
with pathlib.Path(os.environ['TEST_CALLS']).open('a') as f:
    f.write(json.dumps(args)+'\\n')
if args[0]=='shell':
    assert args[-1]=='--wait-cloud-init', args
    if args[1]==os.environ['FAILED_HOST']:
        sys.exit(17)
''')
                vm.chmod(0o755)
                result = subprocess.run(
                    ['bash', str(HERE / 'validate-installed.sh')],
                    env={**os.environ, 'PATH': tmp + os.pathsep + os.environ['PATH'],
                         'TEST_CALLS': str(root / 'calls'), 'FAILED_HOST': failed},
                    capture_output=True, text=True)
                self.assertEqual(result.returncode, 17 if failed else 0, result.stderr)
                calls = [json.loads(x) for x in (root / 'calls').read_text().splitlines()]
                checked = [c[1] for c in calls if c[0] == 'shell']
                self.assertEqual(checked, ['rshim-dpf-host-1'] if failed.endswith('1')
                                 else ['rshim-dpf-host-1', 'rshim-dpf-host-2'])


if __name__ == '__main__':
    unittest.main()
