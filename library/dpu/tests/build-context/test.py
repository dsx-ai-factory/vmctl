#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import unittest

DPU = Path(__file__).resolve().parents[2]
REPOSITORY = DPU.parents[1]
spec = importlib.util.spec_from_file_location('stage_go', REPOSITORY / 'scripts/stage-go-source.py')
STAGE = importlib.util.module_from_spec(spec)
spec.loader.exec_module(STAGE)
PACKAGES = ['library/dpu/shims/nvue/cmd/nico-hardware-shim',
            'library/dpu/shims/flint/cmd/nico-flint',
            'library/dpu/build/cmd/hardware-init', 'library/dpu/build/cmd/firmware-media',
            'library/dpu/build/cmd/firmware-installer', 'devices/mlx5/cmd/mlx5-backend']


class BuildContext(unittest.TestCase):
    def test_hook_stages_sources_without_host_compilation(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary) / 'repository'
            STAGE.stage(REPOSITORY, root, PACKAGES)
            image = root / 'library/dpu'
            shutil.copy2(DPU / 'build-inputs.sh', image)
            shutil.copytree(DPU / 'build', image / 'build', dirs_exist_ok=True,
                            ignore=shutil.ignore_patterns('inputs', 'output', '__pycache__'))
            scripts = root / 'scripts'
            scripts.mkdir()
            for name in ('stage-go-source.py', 'image-build-go.sh'):
                shutil.copy2(REPOSITORY / 'scripts' / name, scripts / name)
            nico = root / 'library/nico'
            nico.mkdir()
            shutil.copy2(REPOSITORY / 'library/nico/resolve-revision.sh', nico)
            revision = 'a' * 40
            (nico / 'source.env').write_text(f'NICO_UPSTREAM_COMMIT={revision}\n')
            scout = nico / 'build-scout.sh'
            scout.write_text('#!/bin/sh\necho "unexpected host Scout build" >&2\nexit 88\n')
            scout.chmod(0o755)
            driver = root / 'devices/mlx5/guest/dma-driver'
            driver.mkdir()
            for name in ('mlx5_packet_dma.c', 'Makefile', 'dkms.conf'):
                (driver / name).write_text('original driver')
            binary = root / 'bin'
            binary.mkdir()
            for name in ('go', 'aarch64-linux-gnu-gcc', 'curl'):
                command = binary / name
                command.write_text('#!/bin/sh\necho "unexpected host compiler or network request" >&2\nexit 89\n')
                command.chmod(0o755)
            env = dict(os.environ, PATH=str(binary) + os.pathsep + os.environ['PATH'], NICO_VERSION=revision)
            context = image / 'build'
            obsolete = ('nico_scout_binary', 'nico_local_hardware_init_binary',
                        'nico_local_firmware_media_binary', 'nico_local_firmware_installer_binary',
                        'nico-hardware-shim', 'nico-flint', 'mlx5-backend')
            (context / 'inputs').mkdir()
            for name in obsolete:
                (context / 'inputs' / name).write_bytes(b'old generated binary')
            subprocess.run(['bash', str(image / 'build-inputs.sh')], env=env, check=True, capture_output=True)
            source = context / 'inputs/go-source'
            self.assertEqual((source / 'devices/mlx5/go.mod').read_text(),
                             (REPOSITORY / 'devices/mlx5/go.mod').read_text())
            for name in obsolete:
                self.assertFalse((context / 'inputs' / name).exists(), name)
            self.assertEqual((context / 'inputs/nico-revision').read_text().strip(), revision)
            dependency = Path('internal/diagnostic/error.go')
            if not (root / dependency).exists():
                dependency = next((root / 'internal/diagnostic').glob('*.go')).relative_to(root)
            changed = (root / dependency).read_text() + '\n// Changed build input.\n'
            (root / dependency).write_text(changed)
            (driver / 'mlx5_packet_dma.c').write_text('changed driver')
            subprocess.run(['bash', str(image / 'build-inputs.sh')], env=env, check=True, capture_output=True)
            self.assertEqual((source / dependency).read_text(), changed)
            self.assertEqual((context / 'inputs/dma-driver/mlx5_packet_dma.c').read_text(), 'changed driver')
            isolated = Path(temporary) / 'isolated'
            shutil.copytree(context, isolated)
            sources = re.findall(r'^\s*(?:source|script)\s*=\s*"([^"]+)"',
                                 (isolated / 'Image.pkr.hcl').read_text(), re.M)
            for value in sources:
                if value.startswith('github.com/'):
                    continue
                path = (isolated / value).resolve()
                self.assertTrue(path.is_relative_to(isolated))
                self.assertTrue(path.exists(), value)

    def test_guest_build_produces_six_helpers_and_only_backend_uses_cgo(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            source = root / 'source'
            STAGE.stage(REPOSITORY, source, PACKAGES)
            binary = root / 'bin'
            binary.mkdir()
            go = binary / 'go'
            go.write_text('''#!/usr/bin/env python3
import json, os, pathlib, sys
args = sys.argv[1:]
with open(os.environ['BUILD_LOG'], 'a') as output:
    output.write(json.dumps({'args': args, 'cgo': os.environ['CGO_ENABLED'],
                            'toolchain': os.environ['GOTOOLCHAIN'], 'cc': os.environ.get('CC')}) + '\\n')
pathlib.Path(args[args.index('-o') + 1]).write_text('fixture binary')
''')
            go.chmod(0o755)
            log = root / 'build.log'
            env = dict(os.environ, PATH=str(binary) + os.pathsep + os.environ['PATH'], BUILD_LOG=str(log))
            output = root / 'output'
            output.mkdir()
            output.chmod(0o1777)
            subprocess.run(['bash', str(DPU / 'build/build-go-tools.sh'), str(source), str(output)],
                           env=env, check=True, capture_output=True)
            self.assertEqual(output.stat().st_mode & 0o7777, 0o1777)
            calls = [json.loads(line) for line in log.read_text().splitlines()]
            self.assertEqual({p.name for p in output.iterdir()}, {'nico-hardware-shim', 'nico-flint',
                             'nico-local-hardware-init', 'nico-local-dpf-media-seed',
                             'nico-local-firmware-installer', 'mlx5-backend'})
            self.assertEqual(len(calls), 6)
            for call in calls:
                self.assertEqual(call['toolchain'], (source / 'go-toolchain').read_text().strip())
                backend = call['args'][-1] == './cmd/mlx5-backend'
                self.assertEqual(call['cgo'], '1' if backend else '0')
                self.assertEqual(Path(call['args'][1]), source / 'devices/mlx5' if backend else source)
                if backend:
                    self.assertEqual(call['cc'], 'gcc')


if __name__ == '__main__':
    unittest.main()
