# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

LAUNCHER = Path(__file__).resolve().parents[4] / 'library/bmc/run-bmc-mock.sh'

class CacheTests(unittest.TestCase):
    def launch(self, cached, offline):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'etc/vm').mkdir(parents=True)
            (root / 'etc/vm/bmc-defaults').write_text('')
            (root / 'etc/containers/registries.conf.d').mkdir(parents=True)
            values = {'BMC_MOCK_IMAGE': 'localhost/nico-netris/bmc-mock:test',
                      'BMC_HARDWARE_PROFILE': 'hpe_proliant_dl380a_gen11',
                      'BMC_MACHINE_ROLE': 'host', 'BMC_INSTANCE_INDEX': '1'}
            values.update({'BMC_DPU_' + part + '_FIRMWARE': 'test' for part in ('BMC','UEFI','BSP','CEC','NIC')})
            (root / 'etc/vm/environment').write_text(''.join(k + '=' + v + '\n' for k,v in values.items()))
            if offline:
                (root / 'etc/vm/bmc-offline').touch()
            podman = root / 'podman'
            podman.write_text('#!/bin/sh\nprintf "%s\n" "$*" >>"$CALL_LOG"\nif [ "$1 $2" = "image exists" ]; then exit "$MISSING"; fi\n')
            podman.chmod(0o755)
            script = LAUNCHER.read_text().replace('/etc/', str(root) + '/etc/').replace('/var/lib/vm-bmc-mock', str(root) + '/state')
            result = subprocess.run(['sh', '-c', script], text=True, capture_output=True,
                env={**os.environ, 'PATH': str(root) + ':' + os.environ['PATH'],
                     'CALL_LOG': str(root / 'calls'), 'MISSING': '0' if cached else '1'})
            return result, (root / 'calls').read_text().splitlines()

    def test_offline_missing_image_fails_without_pull_or_run(self):
        result, calls = self.launch(False, True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('rebuild with the required container', result.stderr)
        self.assertEqual(len(calls), 1)

    def test_offline_cached_image_runs_with_pull_never(self):
        result, calls = self.launch(True, True)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertTrue(calls[-1].startswith('run --pull=never '))
        self.assertFalse(any(c.startswith('pull ') for c in calls))

    def test_missing_bundled_image_never_pulls_without_offline_marker(self):
        result, calls = self.launch(False, False)
        self.assertNotEqual(result.returncode, 0)
        self.assertIn('rebuild with the required container', result.stderr)
        self.assertEqual(len(calls), 1)


class ParentApplicationTests(unittest.TestCase):
    def install(self, missing=False):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            (root / 'etc/vm').mkdir(parents=True)
            (root / 'etc/vm/bmc-defaults').write_text('BMC_MOCK_IMAGE=localhost/parent/bmc:current\n')
            bindir = root / 'bin'
            bindir.mkdir()
            cloud = bindir / 'cloud-init'
            cloud.write_text('#!/bin/sh\nexit 0\n')
            cloud.chmod(0o755)
            podman = bindir / 'podman'
            podman.write_text('''#!/bin/sh
printf '%s\n' "$*" >>"$CALL_LOG"
case "$*" in
  'image exists localhost/parent/bmc:current') exit "$MISSING" ;;
  'image inspect localhost/parent/bmc:current --format {{.Architecture}}') echo arm64 ;;
  'tag localhost/parent/bmc:current localhost/nico-netris/bmc-mock:nico-local-5bd234db9575-vm') ;;
  'image inspect localhost/nico-netris/bmc-mock:nico-local-5bd234db9575-vm --format {{.Id}}') echo sha256:parent ;;
  *) echo 'unexpected container operation' >&2; exit 90 ;;
esac
''')
            podman.chmod(0o755)
            source = Path(__file__).resolve().parents[2] / 'bmc-cached/build/install.sh'
            script = source.read_text().replace('/etc/', str(root) + '/etc/').replace(
                '/var/lib/dbus/', str(root) + '/dbus/')
            result = subprocess.run(['bash', '-c', script], capture_output=True, text=True,
                                    env=dict(os.environ, PATH=str(bindir) + ':' + os.environ['PATH'],
                                             CALL_LOG=str(root / 'calls'), MISSING='1' if missing else '0'))
            recorded = root / 'etc/vm/bmc-cached-image-id'
            return result, (recorded.read_text() if recorded.exists() else None), (root / 'calls').read_text()

    def test_child_records_parent_application_without_archive_or_pull(self):
        result, identity, calls = self.install()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(identity, 'sha256:parent\n')
        self.assertNotIn('pull ', calls)
        self.assertNotIn('load ', calls)

    def test_missing_parent_application_stops_the_build(self):
        result, identity, calls = self.install(missing=True)
        self.assertNotEqual(result.returncode, 0)
        self.assertIsNone(identity)
        self.assertEqual(calls, 'image exists localhost/parent/bmc:current\n')
