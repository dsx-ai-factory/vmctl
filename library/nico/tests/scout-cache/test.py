#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

SOURCE = Path(__file__).resolve().parents[2]

class ScoutCache(unittest.TestCase):
    def test_reuse_and_invalidation(self):
        with tempfile.TemporaryDirectory() as temporary:
            root = Path(temporary)
            recipe = root / 'nico'
            (recipe / 'images/build').mkdir(parents=True)
            shutil.copy2(SOURCE / 'build-scout.sh', recipe / 'build-scout.sh')
            build = recipe / 'images/build/build-arm64-nico.sh'
            build.write_text('''#!/bin/sh
set -eu
printf 'build\\n' >> "$TEST_BUILDS"
mkdir -p "$1/target-arm64-local/aarch64-unknown-linux-gnu/release"
printf 'scout payload\\n' > "$1/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-scout"
chmod +x "$1/target-arm64-local/aarch64-unknown-linux-gnu/release/forge-scout"
''')
            build.chmod(0o755)
            commands = root / 'bin'
            commands.mkdir()
            for name, body in {
                'git': 'exit 0',
                'docker': 'cat "$TEST_BUILDER_ID"',
                'curl': 'exit 99',
                'jq': 'exit 99',
            }.items():
                command = commands / name
                command.write_text('#!/bin/sh\n' + body + '\n')
                command.chmod(0o755)
            builder = root / 'builder-id'
            builder.write_text('sha256:toolchain-one\n')
            builds = root / 'builds'
            env = dict(os.environ, PATH=str(commands)+':'+os.environ['PATH'],
                       XDG_CACHE_HOME=str(root / 'cache'), TEST_BUILDER_ID=str(builder),
                       TEST_BUILDS=str(builds))
            output, revision = root / 'scout', root / 'revision'
            def run(version='a'*40):
                subprocess.run(['bash', str(recipe / 'build-scout.sh'), version,
                                str(output), str(revision)], env=env, check=True,
                               capture_output=True, text=True)
                self.assertEqual(revision.read_text().strip(), version)
                self.assertEqual(output.read_text(), 'scout payload\n')
                return len(builds.read_text().splitlines())
            self.assertEqual(run(), 1)
            output.unlink()
            self.assertEqual(run(), 1)  # Restores output without compiling.
            self.assertEqual(run('b'*40), 2)
            builder.write_text('sha256:toolchain-two\n')
            self.assertEqual(run('b'*40), 3)
            build.write_text(build.read_text()+'\n# recipe change\n')
            self.assertEqual(run('b'*40), 4)
            for cached in (root / 'cache').glob('vmctl/nico-scout/*/forge-scout'):
                cached.write_text('damaged')
            self.assertEqual(run('b'*40), 5)
            for cached in (root / 'cache').glob('vmctl/nico-scout/*/forge-scout'):
                cached.unlink()
            self.assertEqual(run('b'*40), 6)

if __name__ == '__main__':
    unittest.main()
