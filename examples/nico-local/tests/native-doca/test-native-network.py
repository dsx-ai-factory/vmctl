#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Behavioral boot-script tests. No host sysfs, network, or devlink mutations."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parent
SCRIPT = Path(os.environ.get('NATIVE_NETWORK_SCRIPT', ROOT.parents[1] / 'dpu/build/nico-local-native-network'))
MOCK = r'''#!/usr/bin/env python3
import json, os, sys
from pathlib import Path
root=Path(os.environ['MOCK_ROOT']); name=Path(sys.argv[0]).name; args=sys.argv[1:]
with (root/'calls').open('a') as log: log.write(name+' '+' '.join(args)+'\n')
if name=='mountpoint': sys.exit(1)
if name!='devlink': sys.exit(0)
state=json.loads((root/'state').read_text()); pci=args[3].split('/')[-1]; p=state[pci]
if args[:3]==['dev','eswitch','show']:
 if p.get('query_fail'): sys.exit(9)
 print(f'pci/{pci}: mode {p["mode"]} inline-mode none encap-mode basic')
elif args[:3]==['dev','param','show']:
 if p.get('param_query_fail'): sys.exit(9)
 print(f'pci/{pci}:\n  name flow_steering_mode type driver-specific\n    values:\n      cmode runtime value {p["steering"]}')
elif args[:3]==['dev','param','set']:
 assert args[4:]==['name','flow_steering_mode','value','dmfs','cmode','runtime'],args
 if p['mode']=='switchdev' or p.get('set_fail'): sys.exit(9)
 if not p.get('ignore_set'): p['steering']='dmfs'
elif args[:3]==['dev','eswitch','set']:
 assert args[4:]==['mode','switchdev'],args
 if p['steering']!='dmfs': print('unsafe switchdev before dmfs',file=sys.stderr); sys.exit(8)
 p['mode']='switchdev'
else: raise AssertionError(args)
(root/'state').write_text(json.dumps(state))
'''

class BootNetwork(unittest.TestCase):
    def setUp(self):
        self.temp = tempfile.TemporaryDirectory()
        self.addCleanup(self.temp.cleanup)
        self.root = Path(self.temp.name)
        self.sys = self.root / 'sys'
        self.bin = self.root / 'bin'
        self.bin.mkdir()
        for name in ('devlink', 'ip', 'modprobe', 'mountpoint', 'umount'):
            p = self.bin / name
            p.write_text(MOCK)
            p.chmod(0o700)
        self.state = {}
        for port in range(2):
            pci = f'0000:03:00.{port}'
            device = self.sys / 'bus/pci/devices' / pci
            (device / 'net' / f'p{port}').mkdir(parents=True)
            (device / 'net' / f'p{port}' / 'phys_port_name').write_text('p0\n')
            driver = self.sys / 'bus/pci/drivers/mlx5_core'
            driver.mkdir(parents=True, exist_ok=True)
            (device / 'driver').symlink_to(driver)
            self.state[pci] = {'mode': 'legacy', 'steering': 'hmfs'}
        # Only the test copy redirects literal sysfs paths into its fixture.
        self.script = self.root / 'native-network.sh'
        self.script.write_text(SCRIPT.read_text().replace('/sys/', str(self.sys) + '/'))

    def run_script(self):
        (self.root / 'state').write_text(json.dumps(self.state))
        env = dict(os.environ, PATH=str(self.bin)+':'+os.environ['PATH'], MOCK_ROOT=str(self.root))
        result = subprocess.run(['/bin/sh', str(self.script)], env=env, text=True, capture_output=True)
        self.state = json.loads((self.root / 'state').read_text())
        self.calls = (self.root / 'calls').read_text().splitlines() if (self.root / 'calls').exists() else []
        return result

    def test_legacy_selects_dmfs_before_switchdev_and_repeats(self):
        result = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        for pci, state in self.state.items():
            self.assertEqual(state, {'mode': 'switchdev', 'steering': 'dmfs'})
            select = self.calls.index(f'devlink dev param set pci/{pci} name flow_steering_mode value dmfs cmode runtime')
            enable = self.calls.index(f'devlink dev eswitch set pci/{pci} mode switchdev')
            self.assertLess(select, enable)
            self.assertEqual([c for c in self.calls if c.startswith('devlink ') and f'pci/{pci}' in c], [
                f'devlink dev eswitch show pci/{pci}',
                f'devlink dev param set pci/{pci} name flow_steering_mode value dmfs cmode runtime',
                f'devlink dev param show pci/{pci} name flow_steering_mode',
                f'devlink dev eswitch set pci/{pci} mode switchdev',
            ])
        (self.root / 'calls').write_text('')
        result = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertFalse(any('devlink dev param set' in c or 'devlink dev eswitch set' in c for c in self.calls))
        for pci in self.state:
            self.assertEqual([c for c in self.calls if c.startswith('devlink ') and f'pci/{pci}' in c], [
                f'devlink dev eswitch show pci/{pci}',
                f'devlink dev param show pci/{pci} name flow_steering_mode',
            ])

    def test_switchdev_wrong_mode_fails_without_set(self):
        self.state['0000:03:00.0'] = {'mode': 'switchdev', 'steering': 'hmfs'}
        result = self.run_script()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('requires runtime flow_steering_mode=dmfs', result.stderr)
        self.assertFalse(any('devlink dev param set' in c or 'devlink dev eswitch set' in c for c in self.calls))

    def test_failures_never_enter_switchdev(self):
        for flag in ('query_fail', 'param_query_fail', 'set_fail', 'ignore_set'):
            with self.subTest(flag=flag):
                self.state['0000:03:00.0'] = {'mode': 'legacy', 'steering': 'hmfs', flag: True}
                (self.root / 'calls').write_text('')
                result = self.run_script()
                self.assertNotEqual(result.returncode, 0)
                self.assertIn('nico-local-native-network:', result.stderr)
                self.assertFalse(any('devlink dev eswitch set' in c for c in self.calls))

    def test_unknown_mode_fails(self):
        self.state['0000:03:00.0']['mode'] = 'unknown'
        result = self.run_script()
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('unexpected eswitch mode', result.stderr)

    def test_image_builder_without_device_exits_cleanly(self):
        import shutil
        shutil.rmtree(self.sys / 'bus/pci/devices/0000:03:00.0')
        result = self.run_script()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(self.calls, [])

if __name__ == '__main__':
    unittest.main(verbosity=2)
