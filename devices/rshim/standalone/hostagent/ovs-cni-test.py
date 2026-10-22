#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import copy
import importlib.util
import json
import pathlib
import subprocess
import tempfile
import unittest

HERE = pathlib.Path(__file__).parent
spec = importlib.util.spec_from_file_location('ovs_cni', HERE / 'ovs-cni.py')
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class KernelOVSTest(unittest.TestCase):
    def test_changes_only_the_platform_port_type(self):
        config = {
            'cniVersion': '0.3.1', 'name': 'mybrsfc', 'type': 'ovs',
            'interface_type': 'dpdk', 'bridge': 'br-sfc',
            'deviceID': 'mlx5_core.sf.18', 'mtu': 9000,
            'ipam': {'type': 'nv-ipam'},
            'args': {'cni': {'allocateDefaultGateway': True}},
            'prevResult': {'interfaces': [{'name': 'eth0'}]},
        }
        expected = copy.deepcopy(config)
        expected['interface_type'] = 'system'
        self.assertEqual(json.loads(module.adapt(json.dumps(config).encode())), expected)
        self.assertEqual(config['interface_type'], 'dpdk')

    def test_other_requests_are_passed_through_byte_for_byte(self):
        for data in (b'', b'{"type":"ovs","interface_type":"system"}',
                     b'{"type":"ovs","interface_type":"dpdk","bridge":"other"}',
                     b'{"type":"other","interface_type":"dpdk","bridge":"br-sfc"}'):
            with self.subTest(data=data):
                self.assertEqual(module.adapt(data), data)

    def test_real_plugin_output_and_failure_are_preserved(self):
        with tempfile.TemporaryDirectory() as tmp:
            plugin = pathlib.Path(tmp) / 'ovs'
            plugin.write_text(
                '#!/usr/bin/env python3\n'
                'import json, os, sys\n'
                'config=json.load(sys.stdin)\n'
                'assert config["interface_type"] == "system"\n'
                'assert os.environ["CNI_COMMAND"] == "ADD"\n'
                'print(\'{"code":100,"msg":"real plugin failure"}\')\n'
                'print("real plugin diagnostic", file=sys.stderr)\n'
                'sys.exit(17)\n')
            plugin.chmod(0o755)
            # Run the adapter boundary in a process so stdout, stderr, and
            # the original plugin's nonzero exit are verified independently.
            code = ('import importlib.util,sys; '
                    's=importlib.util.spec_from_file_location("adapter",sys.argv[1]); '
                    'm=importlib.util.module_from_spec(s); s.loader.exec_module(m); '
                    'm.main(sys.argv[2])')
            import os
            result = subprocess.run(
                ['python3', '-c', code, str(HERE / 'ovs-cni.py'), str(plugin)],
                input=b'{"type":"ovs","interface_type":"dpdk","bridge":"br-sfc"}',
                capture_output=True, env={**os.environ, 'CNI_COMMAND': 'ADD'})
            self.assertEqual(result.returncode, 17, result.stderr)
            self.assertEqual(result.stdout, b'{"code":100,"msg":"real plugin failure"}\n')
            self.assertEqual(result.stderr, b'real plugin diagnostic\n')


if __name__ == '__main__':
    unittest.main()
