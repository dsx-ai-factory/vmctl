#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch
import runpy
import yaml

class ControllerInputs(unittest.TestCase):
    def test_topology_comes_from_deployment_yaml(self):
        root = Path(__file__).resolve().parents[1]
        render = runpy.run_path(str(root / 'nico-controller/render-inputs.py'))['render']
        stack = yaml.safe_load((root / 'vm.yaml').read_text())
        stack['vms']['nico-netris-demo-nico']['env']['NICO_SITE_API_VIP']['value'] = '192.168.51.231'
        read_text = Path.read_text
        def read(path, *args, **kwargs):
            if path == root / 'vm.yaml':
                return yaml.safe_dump(stack)
            return read_text(path, *args, **kwargs)
        with tempfile.TemporaryDirectory() as output, patch.object(Path, 'read_text', read):
            render(Path(output))
            topology = json.loads((Path(output) / 'topology.json').read_text())
            self.assertEqual(topology['NICO_SITE_API_VIP'], '192.168.51.231')

    def test_two_system_inputs_render_from_current_example(self):
        with tempfile.TemporaryDirectory() as output:
            subprocess.run([sys.executable, str(Path(__file__).with_name('render-inputs.py')), output], check=True)
            topology = json.loads((Path(output) / 'topology.json').read_text())
            self.assertEqual(topology['NICO_LOCAL_HOST_COUNT'], '2')
            # The runtime DNS proxy is reachable without fabric Internet routing.
            self.assertEqual(topology['NICO_SITE_UPSTREAM_DNS'], '10.0.2.3')
            leases = topology['NICO_LOCAL_HOST_LEASES'].split(',')
            self.assertEqual(len(leases), 2)
            self.assertTrue(leases[0].endswith('=192.168.49.5'))
            self.assertTrue(leases[1].endswith('=192.168.49.6'))
            self.assertIsInstance(json.loads((Path(output) / 'native-doca-spec.json').read_text()), dict)

    def test_shared_helpers_are_staged_inside_top_recipe(self):
        example = Path(__file__).resolve().parents[1]
        stage = runpy.run_path(str(example.parent / 'nico-local/stage-build-inputs.py'))['stage']
        with tempfile.TemporaryDirectory() as directory:
            recipe = Path(directory)
            manifest = Path(__file__).parent / 'build/build-inputs.json'
            (recipe / 'build-inputs.json').write_text(manifest.read_text())
            shared = example.parent / 'nico-local'
            stage(recipe, {'PKR_VAR_nico_shared_startup': str(shared)})
            for name in ('configure-controller.py', 'configure-service-uplink.py'):
                self.assertEqual((recipe / 'inputs/shared' / name).read_bytes(), (shared / name).read_bytes())

if __name__ == '__main__':
    unittest.main()
