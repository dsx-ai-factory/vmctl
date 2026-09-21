#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import json
import os
import re
import shlex
from pathlib import Path
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[4]


class HostInstallerPlatform(unittest.TestCase):
    def test_host_imager_uses_requested_architecture(self):
        script = (ROOT / 'library/nico/lab/build-pxe-artifacts.sh').read_text()
        selection = script[script.index('case "$host_arch" in'):script.index('artifact_image=')]
        invocation = script[script.index('docker run --rm --privileged'):]
        invocation = invocation[:invocation.index('\ndocker run --rm --privileged', 1)]
        arguments = shlex.split(invocation)
        body = arguments[-1]
        for architecture, profile in (('x86_64', 'qcow-imager'), ('aarch64', 'qcow-imager-aarch64')):
            with self.subTest(architecture=architecture), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                (root / 'work/qcow-host-extra/opt/forge').mkdir(parents=True)
                binary = root / 'work/qcow-host-extra/opt/forge/nico-local-host-firmware-installer'
                binary.write_text('fixture')
                binary.chmod(0o755)
                mkosi = root / 'vendor/pxe/mkosi/bin/mkosi'
                mkosi.parent.mkdir(parents=True)
                mkosi.write_text('#!/bin/sh\nprintf "%s\\n" "$*" >>"$INVOCATIONS"\n')
                mkosi.chmod(0o755)
                local = body.replace('/vendor/', str(root / 'vendor') + '/').replace('/work/', str(root / 'work') + '/')
                env = dict(os.environ, host_arch=architecture, INVOCATIONS=str(root / 'calls'))
                result = subprocess.run(['bash', '-ec', selection + '\nexport NICO_LOCAL_HOST_IMAGER_PROFILE=$host_imager_profile\n' + local], env=env, capture_output=True, text=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                calls = (root / 'calls').read_text().splitlines()
                self.assertEqual(len(calls), 2)
                self.assertIn('--profile qcow-imager-aarch64 ', calls[0])
                self.assertIn('--profile ' + profile + ' ', calls[1])

    def test_host_imager_is_published_at_architecture_path(self):
        script = (ROOT / 'library/nico/lab/build-pxe-artifacts.sh').read_text()
        start = script.index('if [[ "$build_host_installer" == true ]]; then', script.index('context_dir='))
        end = script.index('install -m 0644 "$work_dir/ipxe/', start)
        publication = script[start:end].replace('/usr/local/libexec/nico-local-installer-media', 'fixture_media')
        for architecture in ('x86_64', 'aarch64'):
            with self.subTest(architecture=architecture), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                for path in ('qcow-output', 'host-qcow-output', 'context/aarch64', 'assets'):
                    (root / path).mkdir(parents=True)
                (root / 'qcow-output/qcow-imager.efi').write_text('DPU ARM installer')
                (root / 'host-qcow-output/qcow-imager.efi').write_text(architecture + ' host installer')
                env = dict(os.environ, host_arch=architecture, build_host_installer='true', work_dir=str(root), context_dir=str(root / 'context'), asset_root=str(root / 'assets'))
                result = subprocess.run(['bash', '-ec', 'fixture_media() { cp "$2" "$3"; }\n' + publication], env=env, capture_output=True, text=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual((root / 'context' / architecture / 'qcow-imager.efi').read_text(), architecture + ' host installer')
                self.assertEqual((root / 'context/aarch64/dpu-qcow-imager.efi').read_text(), 'DPU ARM installer')

    def test_host_binary_uses_selected_platform(self):
        script = (ROOT / 'examples/nico-local-dpf/prepare.sh').read_text()
        start = script.index('  for hardware_command in')
        end = script.index('  build_binary arm64 hbn-ip', start)
        for architecture in ('amd64', 'arm64'):
            with self.subTest(architecture=architecture):
                result = subprocess.run(['bash', '-ec', 'build_binary() { printf "%s %s\\n" "$1" "$2"; }\n' + script[start:end]], env=dict(os.environ, NICO_LOCAL_IMAGE_ARCH=architecture), capture_output=True, text=True)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertIn(architecture + ' host-firmware-installer', result.stdout.splitlines())
                self.assertIn('arm64 firmware-installer', result.stdout.splitlines())

    def test_x86_pxe_refuses_missing_installer(self):
        patch = json.loads((ROOT / 'library/nico/lab/k8s/pxe-dpf-patch.json').read_text())
        init = patch['spec']['template']['spec']['initContainers'][0]
        command = init['command'][-1]
        for present in (False, True):
            with self.subTest(installer_present=present), tempfile.TemporaryDirectory() as directory:
                root = Path(directory)
                for path in ('aarch64', 'x86_64', 'dpu-image/layers/' + '0' * 64):
                    (root / path).mkdir(parents=True)
                for name in ('qcow-imager.efi', 'dpu-qcow-imager.efi', 'scout.efi'):
                    (root / 'aarch64' / name).write_text('ARM fixture')
                for name in ('ipxe.efi', 'scout.efi', 'scout.squashfs'):
                    (root / 'x86_64' / name).write_text('x86 fixture')
                if present:
                    (root / 'x86_64/qcow-imager.efi').write_text('x86 installer')
                (root / 'dpu-image/top-hash').write_text('sha256:' + '0' * 64)
                (root / 'dpu-image/layer-sha256').write_text('1' * 64)
                (root / ('dpu-image/layers/' + '0' * 64 + '/disk.bfb')).write_text('BFB')
                # Run the real init-container command against an isolated filesystem fixture.
                # Rewrite only literal absolute paths; shell variables retain their suffixes.
                local = re.sub(r'(?<![\w$])/(forge-boot-artifacts|aarch64|x86_64|dpu-image|host-image|tftp)(?=[/;" ]|$)',
                               lambda match: str(root / ('published' if match[1] == 'forge-boot-artifacts' else match[1])), command)
                result = subprocess.run(['sh', '-c', local], env=dict(os.environ, NICO_LOCAL_HOST_ARCH='x86_64'), capture_output=True, text=True)
                if present:
                    self.assertEqual(result.returncode, 0, result.stderr)
                    self.assertTrue((root / 'published/blobs/internal/x86_64/qcow-imager.efi').is_file())
                else:
                    self.assertNotEqual(result.returncode, 0, 'PXE accepted an x86 host bundle without its OS installer')


if __name__ == '__main__':
    unittest.main()
