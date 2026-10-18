#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import os
from pathlib import Path
import re
import shutil
import subprocess
import tempfile
import unittest

DPU = Path(__file__).resolve().parents[2]


class BuildContext(unittest.TestCase):
    def test_hook_materializes_changed_inputs_inside_recipe(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            image = root / 'library/dpu'
            (image / 'shims').mkdir(parents=True)
            shutil.copy2(DPU / 'build-inputs.sh', image)
            shutil.copy2(DPU / 'shims/build-arm64.sh', image / 'shims')
            shutil.copytree(DPU / 'build', image / 'build',
                            ignore=shutil.ignore_patterns('inputs', 'output'))
            nico = root / 'library/nico'
            nico.mkdir()
            (nico / 'source.env').write_text('NICO_UPSTREAM_COMMIT=default-revision\n')
            scout = nico / 'build-scout.sh'
            scout.write_text('#!/bin/sh\nset -eu\ntest "$1" = requested-revision\n'
                             'printf "%s" "$PAYLOAD" > "$2"\nchmod +x "$2"\n'
                             'printf "%s" "$1" > "$3"\n')
            scout.chmod(0o755)
            driver = root / 'devices/mlx5/guest/dma-driver'
            driver.mkdir(parents=True)
            for name in ('mlx5_packet_dma.c', 'Makefile', 'dkms.conf'):
                (driver / name).write_text('original driver')
            binary = root / 'bin'
            binary.mkdir()
            go = binary / 'go'
            go.write_text('#!/usr/bin/env python3\nimport os, pathlib, sys\n'
                          'p=pathlib.Path(sys.argv[sys.argv.index("-o")+1])\n'
                          'p.write_text(os.environ["PAYLOAD"])\np.chmod(0o755)\n')
            go.chmod(0o755)
            env = dict(os.environ, PATH=str(binary) + os.pathsep + os.environ['PATH'],
                       DPU_CC='true', PAYLOAD='first binary', NICO_VERSION='requested-revision')
            subprocess.run(['bash', str(image / 'build-inputs.sh')], env=env, check=True,
                           capture_output=True)
            context = image / 'build'
            self.assertEqual((context / 'inputs/mlx5-backend').read_text(), 'first binary')
            for name in ('nico_scout_binary', 'nico_local_hardware_init_binary',
                         'nico_local_firmware_media_binary', 'nico_local_firmware_installer_binary'):
                self.assertEqual((context / 'inputs' / name).read_text(), 'first binary')
            self.assertEqual((context / 'inputs/nico-revision').read_text(), 'requested-revision')
            env['PAYLOAD'] = 'changed binary'
            (driver / 'mlx5_packet_dma.c').write_text('changed driver')
            subprocess.run(['bash', str(image / 'build-inputs.sh')], env=env, check=True,
                           capture_output=True)
            self.assertEqual((context / 'inputs/mlx5-backend').read_text(), 'changed binary')
            self.assertEqual((context / 'inputs/dma-driver/mlx5_packet_dma.c').read_text(),
                             'changed driver')
            # Every file consumed by the recipe must survive copying only its context.
            isolated = root / 'isolated'
            shutil.copytree(context, isolated)
            sources = re.findall(r'^\s*(?:source|script)\s*=\s*"([^"]+)"',
                                 (isolated / 'Image.pkr.hcl').read_text(), re.M)
            for source in sources:
                if source.startswith('github.com/'):
                    continue
                path = (isolated / source).resolve()
                self.assertTrue(path.is_relative_to(isolated))
                self.assertTrue(path.is_file(), source)


if __name__ == '__main__':
    unittest.main()
