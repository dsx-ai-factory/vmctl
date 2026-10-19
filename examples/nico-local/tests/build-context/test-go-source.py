# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[4]
spec = importlib.util.spec_from_file_location('go_source', ROOT / 'scripts/stage-go-source.py')
stager = importlib.util.module_from_spec(spec)
spec.loader.exec_module(stager)


class GoSource(unittest.TestCase):
    def test_closure_tracks_shared_source_modules_and_toolchain_without_binaries(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary) / 'repo'
            source = root / 'devices/helper/cmd/server'
            source.mkdir(parents=True)
            (root / 'go.mod').write_text('module example.test/repo\ngo 1.26.0\ntoolchain go1.26.7\n')
            (root / 'go.sum').write_text('checksum\n')
            (root / 'devices/helper/go.mod').write_text('module example.test/repo/devices/helper\nreplace example.test/repo => ../..\n')
            (root / 'devices/helper/go.sum').write_text('nested checksum\n')
            (source / 'main.go').write_text('package main\nimport "example.test/repo/internal/shared"\nfunc main() {}\n')
            (source / 'main_test.go').write_text('package main\n')
            (source / 'old-binary').write_bytes(b'ELF')
            shared = root / 'internal/shared'
            shared.mkdir(parents=True)
            (shared / 'shared.go').write_text('package shared\nconst Version = 1\n')
            unrelated = root / 'internal/unrelated'
            unrelated.mkdir()
            (unrelated / 'unused.go').write_text('package unrelated\n')
            output = Path(temporary) / 'staged'
            stager.stage(root, output, ['devices/helper/cmd/server'])
            self.assertEqual((output / 'go-toolchain').read_text(), 'go1.26.7\n')
            self.assertTrue((output / 'image-build-go.sh').is_file())
            self.assertTrue((output / 'devices/helper/go.sum').is_file())
            self.assertTrue((output / 'internal/shared/shared.go').is_file())
            self.assertFalse((output / 'internal/unrelated').exists())
            self.assertFalse((output / 'devices/helper/cmd/server/main_test.go').exists())
            self.assertFalse((output / 'devices/helper/cmd/server/old-binary').exists())
            (shared / 'shared.go').write_text('package shared\nconst Version = 2\n')
            stager.stage(root, output, ['devices/helper/cmd/server'])
            self.assertIn('Version = 2', (output / 'internal/shared/shared.go').read_text())
            with self.assertRaises(ValueError):
                stager.stage(root, output, ['missing'])
            self.assertIn('Version = 2', (output / 'internal/shared/shared.go').read_text())

    def test_guest_compiler_receives_pinned_cross_compile_and_nested_module_inputs(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            source = root / 'source'
            source.mkdir()
            (source / 'go-toolchain').write_text('go1.26.7\n')
            binary = root / 'go'
            binary.write_text('#!/usr/bin/env python3\nimport json, os, sys\n'
                'with open(os.environ["RECORD"], "w") as log: json.dump({"args":sys.argv[1:],'
                '"env":{name:os.environ[name] for name in ("GOTOOLCHAIN","GOARCH","GOOS","CGO_ENABLED","GOWORK")}},log)\n')
            binary.chmod(0o755)
            env = dict(os.environ, PATH=str(root) + os.pathsep + os.environ['PATH'], RECORD=str(root / 'record'))
            env.pop('CGO_ENABLED', None)
            for arch, cgo, module in (('arm64', '0', '.'), ('amd64', '1', 'devices/mlx5')):
                current = dict(env)
                if cgo == '1':
                    current['CGO_ENABLED'] = cgo
                result = subprocess.run(['bash', str(ROOT / 'scripts/image-build-go.sh'), str(source),
                    arch, str(root / 'output'), './cmd/helper', module], env=current, capture_output=True, text=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                record = json.loads((root / 'record').read_text())
                self.assertEqual(record['env'], {'GOTOOLCHAIN':'go1.26.7','GOARCH':arch,'GOOS':'linux',
                                                'CGO_ENABLED':cgo,'GOWORK':'off'})
                self.assertEqual(record['args'], ['-C', str(source) + '/' + module, 'build',
                    '-mod=readonly', '-buildvcs=false', '-trimpath', '-o', str(root / 'output'), './cmd/helper'])

    def test_guest_recipes_compile_runtime_and_installer_architectures(self):
        recipes = {
            'examples/nico-local/host-os/build': {'tenant-bgp': 'native'},
            'examples/nico-local/bmc/build': {'bmc-proxy': 'native',
                'firmware-installer':'arm64', 'installer-media':'native'},
            'library/nico/lab/build': {'dhcp-relay':'native', 'registry-proxy':'native',
                'installer-media':'native', 'host-firmware-installer':'arm64',
                'firmware-installer':'arm64', 'nico-local-tftpd':'native', 'nico-local-oci-append':'native'},
        }
        recipes['library/nico/lab-arm64/build'] = recipes['library/nico/lab/build']
        for recipe, expected in recipes.items():
            for machine, arch in (('x86_64', 'amd64'), ('aarch64', 'arm64')):
                with self.subTest(recipe=recipe, machine=machine), tempfile.TemporaryDirectory() as temporary:
                    root = Path(temporary)
                    source = root / 'source'
                    source.mkdir()
                    (source / 'image-build-go.sh').write_text(
                        'printf "%s %s\\n" "$2" "$4" >> "$RECORD"\n')
                    uname = root / 'uname'
                    uname.write_text('#!/bin/sh\necho ' + machine + '\n')
                    uname.chmod(0o755)
                    script = (ROOT / recipe / 'build-go-tools.sh').read_text().replace(
                        '/tmp/go-source', str(source)).replace('/tmp/vmctl-go-cache', str(root / 'cache'))
                    result = subprocess.run(['bash', '-c', script], env=dict(os.environ,
                        PATH=str(root) + os.pathsep + os.environ['PATH'], RECORD=str(root / 'calls')),
                        text=True, capture_output=True)
                    self.assertEqual(result.returncode, 0, result.stderr)
                    actual = {Path(package).name: target for target, package in
                              (line.split() for line in (root / 'calls').read_text().splitlines())}
                    self.assertEqual(actual, {name: arch if target == 'native' else target
                                              for name, target in expected.items()})

    def test_example_manifests_stage_real_source_only(self):
        spec = importlib.util.spec_from_file_location('inputs', ROOT / 'examples/nico-local/stage-build-inputs.py')
        inputs = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(inputs)
        for recipe in ('examples/nico-local/host-os/build', 'examples/nico-local/bmc/build', 'library/nico/lab/build', 'library/nico/lab-arm64/build'):
            with self.subTest(recipe=recipe), tempfile.TemporaryDirectory() as temporary:
                root = Path(temporary)
                manifest = json.loads((ROOT / recipe / 'build-inputs.json').read_text())
                source_input = manifest['nico_local_go_source']
                (root / 'build-inputs.json').write_text(json.dumps({'nico_local_go_source':source_input}))
                inputs.stage(root, {})
                source = root / 'inputs/go-source'
                for package in source_input['packages']:
                    self.assertTrue(list((source / package).glob('*.go')), package)
                self.assertFalse(list(source.rglob('*_test.go')))
                self.assertFalse(list(source.rglob('*.a')))
                if recipe != 'examples/nico-local/host-os/build':
                    self.assertTrue((source / 'internal/installermedia/media.go').is_file())
                    self.assertTrue((source / 'internal/diagnostic/error.go').is_file())


if __name__ == '__main__':
    unittest.main()
