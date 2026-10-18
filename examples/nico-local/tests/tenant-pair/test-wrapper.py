# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

EXAMPLE = Path(__file__).resolve().parents[2]


class AllocationWrapper(unittest.TestCase):
    def test_readiness_precedes_allocation_and_exports_two_host_policy(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            example = root / 'examples/nico-local'
            example.mkdir(parents=True)
            for name in ('configure-tenant.sh', 'progress.sh'):
                shutil.copy2(EXAMPLE / name, example / name)
            (example / 'topology.sh').write_text(':\n')
            (example / 'host-platform.sh').write_text('nico_local_select_host_platform() { :; }\n')
            for name in ('configure-service-uplink.py', 'configure-service-bgp.py',
                         'verify-service-bgp.py', 'verify-admin-routes.py'):
                (example / name).write_text(
                    'import os\nfrom pathlib import Path\n'
                    'with open(os.environ["CALL_LOG"], "a") as log: log.write(Path(__file__).name + "\\n")\n'
                    'if os.environ.get("FAIL_STAGE") == Path(__file__).name: raise SystemExit(9)\n')
            token = example / 'get-token.sh'
            token.write_text('#!/bin/sh\necho fixture-token\n')
            token.chmod(0o755)
            allocate = root / 'library/nico/lab/build/configure-vpc.sh'
            allocate.parent.mkdir(parents=True)
            allocate.write_text('#!/usr/bin/env python3\nimport os, json, sys, subprocess\n'
                'with open(os.environ["CALL_LOG"], "a") as log: log.write("allocate\\n")\n'
                'json.dump({"isolation": os.environ["NICO_LOCAL_VERIFY_UNALLOCATED_HOST"], '
                '"wait": os.environ["NICO_LOCAL_VPC_WAIT_SECONDS"], "token": sys.stdin.read(), "refreshed": subprocess.check_output([os.environ["NICO_REST_TOKEN_COMMAND"]], text=True)}, '
                'open(os.environ["RESULT"], "w"))\n')
            allocate.chmod(0o755)
            base = {k: v for k, v in os.environ.items() if k not in ('NICO_LOCAL_VPC_WAIT_SECONDS', 'FAIL_STAGE')}
            base.update(CALL_LOG=str(root / 'calls'), RESULT=str(root / 'result'))
            expected = ['configure-service-uplink.py', 'configure-service-bgp.py',
                        'verify-service-bgp.py', 'verify-admin-routes.py', 'allocate']
            for override in (None, '42'):
                env = dict(base)
                if override:
                    env['NICO_LOCAL_VPC_WAIT_SECONDS'] = override
                (root / 'calls').write_text('')
                result = subprocess.run(['bash', str(example / 'configure-tenant.sh')], env=env,
                                        capture_output=True, text=True, timeout=10)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual((root / 'calls').read_text().splitlines(), expected)
                self.assertEqual(json.loads((root / 'result').read_text()),
                    {'isolation': 'false', 'wait': override or '1800', 'token': 'fixture-token\n', 'refreshed': 'fixture-token\n'})
            (root / 'calls').write_text('')
            (root / 'result').unlink()
            result = subprocess.run(['bash', str(example / 'configure-tenant.sh')],
                env=dict(base, FAIL_STAGE='verify-admin-routes.py'), capture_output=True, timeout=10)
            self.assertEqual(result.returncode, 9)
            self.assertEqual((root / 'calls').read_text().splitlines(), expected[:-1])
            self.assertFalse((root / 'result').exists())


if __name__ == '__main__':
    unittest.main()
