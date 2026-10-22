#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Exercise preparation when the disposable seed image ignores shutdown."""
import json
import os
import pathlib
import subprocess
import tempfile
import unittest

HERE = pathlib.Path(__file__).parent


class PrepareInstallerTargetTest(unittest.TestCase):
    def test_targets_are_off_and_seeds_detached_before_restarting(self):
        with tempfile.TemporaryDirectory() as root:
            path = pathlib.Path(root)
            command = path / 'vm'
            command.write_text('''#!/usr/bin/env python3
import json, os, pathlib, sys
state_path = pathlib.Path(os.environ['TEST_STATE'])
state = json.loads(state_path.read_text()) if state_path.exists() else {}
args = sys.argv[1:]
with pathlib.Path(os.environ['TEST_COMMANDS']).open('a') as output:
    output.write(json.dumps(args) + '\\n')
if args[0] in ('stop', 'kill', 'start'):
    name = args[1]
    assert name in ('rshim-dpf-dpu-1', 'rshim-dpf-dpu-2'), args
    target = state.setdefault(name, {'running': True, 'seed': True})
    if args[0] == 'stop':
        sys.exit('initial guest ignored the shutdown request')
    if args[0] == 'kill':
        target['running'] = False
    else:
        assert not target['running'] and not target['seed'], target
        target['running'] = True
        target['prepared'] = True
elif args[:2] == ['machine', 'detach-config-drive']:
    target = state[args[2]]
    assert not target['running'], 'cannot detach a running target seed'
    target['seed'] = False
else:
    assert all(t.get('prepared') for t in state.values()) and len(state) == 2
state_path.write_text(json.dumps(state))
''')
            command.chmod(0o755)
            result = subprocess.run(['bash', str(HERE / 'bootstrap.sh')],
                                    env={**os.environ, 'PATH': root + os.pathsep + os.environ['PATH'],
                                         'TEST_STATE': str(path / 'state.json'),
                                         'TEST_COMMANDS': str(path / 'commands.jsonl')},
                                    capture_output=True, text=True, timeout=20)
            self.assertEqual(result.returncode, 0, result.stderr)
            state = json.loads((path / 'state.json').read_text())
            self.assertEqual(set(state), {'rshim-dpf-dpu-1', 'rshim-dpf-dpu-2'})
            for target in state.values():
                self.assertEqual(target, {'running': True, 'seed': False, 'prepared': True})
            calls = [json.loads(line) for line in (path / 'commands.jsonl').read_text().splitlines()]
            label_index = next(i for i, call in enumerate(calls) if 'node-role.kubernetes.io/worker=' in call)
            self.assertIn('provisioning.dpu.nvidia.com/reboot-method=external', calls[label_index])
            self.assertIn('provisioning.dpu.nvidia.com/dpu-reboot-after-install=', calls[label_index])
            operator_index = next(i for i, call in enumerate(calls)
                                  if call[0] == 'shell' and '/tmp/dpf-install-operator.sh' in call)
            self.assertLess(label_index, operator_index)


if __name__ == '__main__':
    unittest.main()
