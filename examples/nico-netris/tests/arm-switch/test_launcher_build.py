# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

BUILD = Path(__file__).resolve().parent / 'build'

class LauncherBuildTests(unittest.TestCase):
    def test_recipe_compiles_current_context_source(self):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            for name in ('build-launcher.sh', 'nv-launcher.c'):
                shutil.copyfile(BUILD / name, root / name)
            compiler = root / 'cc'
            compiler.write_text('#!/bin/sh\nset -eu\ncp nv-launcher.c nv-launcher\n')
            compiler.chmod(0o755)
            env = dict(os.environ, PATH=str(root) + ':' + os.environ['PATH'])
            for version in ('first source', 'changed source'):
                (root / 'nv-launcher.c').write_text(version)
                subprocess.run(['sh', str(root / 'build-launcher.sh')], env=env, check=True)
                self.assertEqual((root / 'nv-launcher').read_text(), version)
        recipe = (BUILD / 'Image.pkr.hcl').read_text()
        self.assertIn('"nv-launcher.c"', recipe)
        self.assertIn('sudo sh /tmp/arm-switch-runtime/build-launcher.sh', recipe)
        self.assertNotIn('cp /tmp/arm-payload/nv-launcher', recipe)

if __name__ == '__main__':
    unittest.main()
