# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Exercise the cache boundary without building images or starting VMs."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

EXAMPLE = Path(os.environ.get('NETRIS_TEST_EXAMPLE', Path(__file__).resolve().parents[2]))


class BuildInputsTests(unittest.TestCase):
    def setUp(self):
        self.temporary = tempfile.TemporaryDirectory()
        self.addCleanup(self.temporary.cleanup)
        self.root = Path(self.temporary.name)
        self.bin = self.root / 'bin'
        self.bin.mkdir()
        self.record = self.root / 'calls.json'
        vm = self.bin / 'vm'
        vm.write_text('''#!/usr/bin/env python3
import json, os, sys
from pathlib import Path
recipe = Path(sys.argv[-1])
inputs = recipe / 'inputs'
record = {'arguments': sys.argv[1:], 'files': {
    str(p.relative_to(inputs)): p.read_text() for p in inputs.rglob('*') if p.is_file()
}}
Path(os.environ['BUILD_RECORD']).write_text(json.dumps(record))
sys.exit(int(os.environ.get('BUILD_EXIT', '0')))
''')
        vm.chmod(0o755)
        go = self.bin / 'go'
        go.write_text('#!/bin/sh\necho "unexpected host compiler" >&2\nexit 99\n')
        go.chmod(0o755)
        self.env = dict(os.environ, PATH=str(self.bin) + os.pathsep + os.environ['PATH'],
                        BUILD_RECORD=str(self.record), PYTHONDONTWRITEBYTECODE='1')

    def recipe(self, name):
        source = EXAMPLE / name / 'build'
        target = self.root / name / 'build'
        shutil.copytree(source, target, ignore=shutil.ignore_patterns('inputs', 'output', '__pycache__'))
        return target

    def build(self, recipe, **environment):
        return subprocess.run(['bash', str(EXAMPLE / 'build-image.sh'), 'test/image', str(recipe)],
                              env=dict(self.env, **environment), capture_output=True, text=True)

    def test_vendor_bytes_are_staged_before_each_cache_lookup(self):
        for component, name in [('veos-disk', 'source_disk'), ('sonic-disk', 'source_disk'),
                                ('netris-controller', 'netris_installer_file')]:
            with self.subTest(component=component):
                recipe = self.recipe(component)
                source = self.root / 'vendor input'
                for content in ('first version', 'changed version'):
                    source.write_text(content)
                    result = self.build(recipe, **{'PKR_VAR_' + name: str(source)})
                    self.assertEqual(result.returncode, 0, result.stderr)
                    record = json.loads(self.record.read_text())
                    self.assertEqual(record['files'][name], content)
                    self.assertNotIn('--no-cache', record['arguments'])
                    self.assertFalse((recipe / 'inputs' / name).is_symlink())

    def test_missing_input_preserves_previous_payload_without_invoking_vm(self):
        recipe = self.recipe('veos-disk')
        source = self.root / 'disk'
        source.write_text('previous valid input')
        self.assertEqual(self.build(recipe, PKR_VAR_source_disk=str(source)).returncode, 0)
        self.record.unlink()
        result = self.build(recipe, PKR_VAR_source_disk=str(self.root / 'missing'))
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('expected build input file:', result.stderr)
        self.assertFalse(self.record.exists())
        self.assertEqual((recipe / 'inputs/source_disk').read_text(), 'previous valid input')

    def test_compute_stages_source_and_toolchain_without_host_compilation(self):
        recipe = self.recipe('compute-os')
        result = self.build(recipe)
        self.assertEqual(result.returncode, 0, result.stderr)
        files = json.loads(self.record.read_text())['files']
        self.assertIn('go-source/go.mod', files)
        self.assertIn('go-source/go-toolchain', files)
        self.assertIn('go-source/image-build-go.sh', files)
        self.assertTrue(any(name.startswith('go-source/examples/nico-local/src/tenant-bgp/')
                            and name.endswith('.go') for name in files))

    def test_build_failure_is_returned(self):
        result = self.build(self.recipe('nfs-storage'), BUILD_EXIT='23')
        self.assertEqual(result.returncode, 23, result.stderr)


if __name__ == '__main__':
    unittest.main()
