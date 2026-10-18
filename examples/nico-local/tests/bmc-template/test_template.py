# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

RECIPE = Path(__file__).resolve().parents[2] / 'bmc/build'
REVISION = 'a' * 40


def executable(path, code):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text('#!/usr/bin/env python3\n' + code)
    path.chmod(0o755)


class InstallerBuild(unittest.TestCase):
    def build(self, revision=REVISION, fetched=REVISION, missing=False):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            commands = root / 'bin'
            commands.mkdir()
            assets = root / 'assets'
            shutil.copytree(RECIPE / 'installer', assets)
            tools = root / 'tools'
            tools.mkdir()
            if not missing:
                (tools / 'nico-local-firmware-installer').write_text('ARM firmware installer fixture')
            executable(tools / 'nico-local-installer-media', '''import pathlib,sys
assert sys.argv[1] == 'template'
assert pathlib.Path(sys.argv[2]).read_text() == 'UKI with ARM firmware installer fixture'
pathlib.Path(sys.argv[3]).write_text('reusable installer template')
''')
            source = root / 'upstream'
            profile = source / 'pxe/mkosi.profiles/qcow-imager-aarch64'
            profile.mkdir(parents=True)
            (profile / 'mkosi.conf').write_text('[Content]\nPackages=\n qemu-utils\n')
            (source / 'pxe/mkosi.conf').write_text('[Output]\nFormat=uki\n')
            executable(source / 'pxe/mkosi/bin/mkosi', '''import pathlib,sys
options = dict(arg.split('=',1) for arg in sys.argv[1:] if '=' in arg)
extra = pathlib.Path(options['--extra-tree'])
assert (extra / 'etc/systemd/network/dhcp.network').is_file()
assert (extra / 'opt/forge/disk_imaging.sh').is_file()
firmware = (extra / 'opt/forge/nico-local-dpf-firmware-installer').read_text()
(pathlib.Path(options['--output-dir']) / 'qcow-imager.efi').write_text('UKI with ' + firmware)
''')
            executable(commands / 'git', '''import os,pathlib,shutil,sys
with open(os.environ['CALLS'],'a') as log: log.write('git ' + ' '.join(sys.argv[1:])+'\\n')
if sys.argv[1]=='init': shutil.copytree(os.environ['UPSTREAM'],sys.argv[2])
if 'rev-parse' in sys.argv: print(os.environ['FETCHED'])
''')
            executable(commands / 'apt-get', '''import os,sys
with open(os.environ['CALLS'],'a') as log: log.write('apt '+ ' '.join(sys.argv[1:])+'\\n')
''')
            executable(commands / 'uname', "print('aarch64')\n")
            output = root / 'template.img'
            result = subprocess.run(['bash', str(RECIPE / 'build-installer-template.sh'),
                                     str(assets), str(output)], capture_output=True, text=True,
                env={**os.environ, 'PATH': str(commands)+':'+os.environ['PATH'],
                     'NICO_REVISION': revision, 'NICO_LOCAL_BUILD_TOOLS': str(tools),
                     'CALLS': str(root / 'calls'), 'UPSTREAM': str(source), 'FETCHED': fetched})
            calls = (root / 'calls').read_text() if (root / 'calls').exists() else ''
            return result, output.read_text() if output.exists() else None, calls

    def test_build_owns_uki_and_template(self):
        result, output, calls = self.build()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(output, 'reusable installer template')
        self.assertIn('fetch --depth 1 --no-tags origin ' + REVISION, calls)
        self.assertIn('submodule update --init --depth 1 pxe/mkosi', calls)

    def test_installs_boot_build_tools_without_host_bootloader_integration(self):
        result, _, calls = self.build()
        self.assertEqual(result.returncode, 0, result.stderr)
        packages = set()
        for call in calls.splitlines():
            if call.startswith('apt install '):
                packages.update(call.split()[2:])
        self.assertNotIn('systemd-boot', packages,
                         'systemd-boot installs itself into the BMC EFI partition')
        self.assertTrue({'systemd-boot-tools', 'systemd-boot-efi',
                         'systemd-ukify'} <= packages)

    def test_wrong_revision_does_not_create_template(self):
        result, output, _ = self.build(fetched='b' * 40)
        self.assertNotEqual(result.returncode, 0)
        self.assertIsNone(output)
        self.assertIn('does not match requested revision', result.stderr)

    def test_missing_inputs_fail_before_install_or_fetch(self):
        result, output, calls = self.build(missing=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIsNone(output)
        self.assertEqual(calls, '')

    def test_mutable_revision_is_rejected(self):
        result, output, calls = self.build(revision='main')
        self.assertNotEqual(result.returncode, 0)
        self.assertIsNone(output)
        self.assertEqual(calls, '')


if __name__ == '__main__':
    unittest.main()
