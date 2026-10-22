#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Check that the controller receives the fixture CA before chart access."""
import json
import os
import pathlib
import subprocess
import tempfile
import unittest

HERE = pathlib.Path(__file__).parent


class ControllerTrustTest(unittest.TestCase):
    def test_controller_gets_public_ca_without_replacing_its_image_or_command(self):
        with tempfile.TemporaryDirectory() as root:
            path = pathlib.Path(root)
            kubectl = path / 'kubectl'
            kubectl.write_text('''#!/usr/bin/env python3
import json, os, pathlib, sys
args = sys.argv[1:]
data = sys.stdin.read() if '--patch-file=/dev/stdin' in args or '-f' in args else ''
with pathlib.Path(os.environ['TEST_COMMANDS']).open('a') as log:
    log.write(json.dumps({'args': args, 'data': data}) + '\\n')
''')
            kubectl.chmod(0o755)
            commands = path / 'commands.jsonl'
            result = subprocess.run(['bash', str(HERE / 'install-controller-trust.sh')],
                                    env={**os.environ, 'PATH': root + os.pathsep + os.environ['PATH'],
                                         'TEST_COMMANDS': str(commands)},
                                    capture_output=True, text=True, timeout=20)
            self.assertEqual(result.returncode, 0, result.stderr)
            calls = [json.loads(line) for line in commands.read_text().splitlines()]
            ca = next(c for c in calls if 'create' in c['args'] and 'configmap' in c['args'])
            self.assertIn('--from-file=registry.crt=/usr/local/share/ca-certificates/rshim-registry.crt', ca['args'])
            patch_call = next(c for c in calls if 'patch' in c['args'])
            self.assertIn('deployment/dpuservice-controller-manager', patch_call['args'])
            self.assertIn('--type=strategic', patch_call['args'])
            pod = json.loads(patch_call['data'])['spec']['template']['spec']
            container, = pod['containers']
            self.assertEqual(container['name'], 'manager')
            self.assertNotIn('image', container)
            self.assertNotIn('command', container)
            self.assertNotIn('args', container)
            env = {e['name']: e['value'] for e in container['env']}
            mount, = container['volumeMounts']
            self.assertTrue(mount['readOnly'])
            self.assertIn(mount['mountPath'], env['SSL_CERT_DIR'].split(':'))
            self.assertIn('/etc/ssl/certs', env['SSL_CERT_DIR'].split(':'))
            volume, = pod['volumes']
            self.assertEqual(volume['name'], mount['name'])
            self.assertEqual(volume['configMap']['name'], 'rshim-registry-ca')
            self.assertTrue(any('rollout' in c['args'] for c in calls))


if __name__ == '__main__':
    unittest.main()
