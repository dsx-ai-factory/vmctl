# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: Apache-2.0
"""Exercise the packaged hooks through the actual shared first-boot sequence."""
import os
from pathlib import Path
import shutil
import subprocess
import tempfile
import unittest

ROOT = Path(__file__).resolve().parents[4]
BUILD = ROOT / 'examples/nico-netris/nico-controller/build'


class ImageStartupTests(unittest.TestCase):
    def exercise(self, fail_dns=False):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            log = root / 'calls'
            env = dict(os.environ, NICO_NETRIS_STARTUP_BIN=str(root), STARTUP_LOG=str(log),
                       PATH=str(root) + os.pathsep + os.environ['PATH'])
            def script(name, body):
                path = root / name
                path.write_text('#!/bin/sh\nset -eu\n' + body)
                path.chmod(0o755)
                return str(path)
            for name in ('configure-runtime', 'prepare-control-plane'):
                path = root / ('nico-netris-' + name)
                shutil.copyfile(BUILD / (name + '.sh'), path)
                path.chmod(0o755)
            base = root / 'nico-netris-base-first-boot'
            shutil.copyfile(ROOT / 'library/nico/lab-arm64/build/first-boot.sh', base)
            base.chmod(0o755)
            env['NICO_NETRIS_BASE_RUNTIME'] = script('base-runtime', 'echo runtime >> "$STARTUP_LOG"\n')
            env['NICO_NETRIS_ATTACH_COMMAND'] = script('attach', 'echo attach >> "$STARTUP_LOG"\n')
            script('python3', 'echo "hook-$2" >> "$STARTUP_LOG"\n' +
                   ('[ "$2" != prepare ] || exit 42\n' if fail_dns else ''))
            for variable, name in {
                'VM_NICO_DEPS_FIRST_BOOT_COMMAND': 'deps',
                'VM_NICO_CONFIGURE_TOPOLOGY_COMMAND': 'topology',
                'NICO_LOCAL_CONFIGURE_DPF_BFB_COMMAND': 'bfb',
                'NICO_LOCAL_CONFIGURE_HBN_CHART_COMMAND': 'hbn',
                'NICO_LOCAL_CONFIGURE_OVS_CNI_COMMAND': 'ovs',
                'VM_NICO_REFRESH_CERTIFICATES_COMMAND': 'certificates',
                'VM_NICO_SYSTEMCTL_COMMAND': 'vault',
                'NICO_LOCAL_START_SITE_AGENT_COMMAND': 'agent',
                'NICO_LOCAL_PROVISION_LAB_COMMAND': 'provision',
                'NICO_LOCAL_CHECK_PUBLISHED_SERVICES_COMMAND': 'published',
                'VM_NICO_NETWORK_DIAGNOSTICS_COMMAND': 'diagnostics',
            }.items():
                env[variable] = script(name, 'echo ' + name + ' >> "$STARTUP_LOG"\n')
            environment = root / 'environment'
            environment.touch()
            env.update(VM_NICO_ENVIRONMENT_FILE=str(environment), VM_NICO_READY_FILE=str(root/'ready'),
                       VM_NICO_INITIALIZED_FILE=str(root/'initialized'), VM_NICO_SERIAL_DEVICE=str(root/'serial'))
            result = subprocess.run(['sh', str(BUILD/'first-boot.sh')], env=env, capture_output=True, text=True)
            return result, log.read_text().splitlines(), (root/'initialized').exists()

    def test_image_owns_serialized_runtime_and_dns_hooks(self):
        result, calls, initialized = self.exercise()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertLess(calls.index('runtime'), calls.index('hook-runtime'))
        self.assertLess(calls.index('certificates'), calls.index('hook-prepare'))
        self.assertLess(calls.index('hook-prepare'), calls.index('attach'))
        self.assertLess(calls.index('attach'), calls.index('provision'))
        self.assertTrue(initialized)

    def test_failed_dns_cannot_activate_or_publish_initialization(self):
        result, calls, initialized = self.exercise(fail_dns=True)
        self.assertEqual(result.returncode, 42)
        self.assertNotIn('attach', calls)
        self.assertNotIn('provision', calls)
        self.assertFalse(initialized)
