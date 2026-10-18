#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run probe entrypoints with external commands replaced by deterministic fixtures."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest

EXAMPLE = Path(__file__).resolve().parents[2]


class ProbeTest(unittest.TestCase):
    def setUp(self):
        self.work = tempfile.TemporaryDirectory()
        self.addCleanup(self.work.cleanup)
        self.root = Path(self.work.name)
        self.env = {**os.environ, 'PATH': str(self.root) + ':' + os.environ['PATH'],
                    'VM_BIN': str(self.root / 'vm'), 'KUBECTL_BIN': str(self.root / 'kubectl'),
                    'NICO_LOCAL_HOST_COUNT': '2', 'NICO_LOCAL_BMC_WAIT_SECONDS': '5',
                    'NICO_LOCAL_BMC_RETRY_DELAY_SECONDS': '1', 'PROBE_FIXTURE': str(self.root)}
        for name in ('topology.sh', 'host-platform.sh', 'verify.sh', 'verify-firmware.sh', 'check-native-stack.sh'):
            (self.root / name).write_text((EXAMPLE / name).read_text())
        (self.root / 'clock').write_text('0')
        self.command('date', 'cat "$PROBE_FIXTURE/clock"')
        self.command('sleep', 'exit 0')

    def command(self, name, body, interpreter='/bin/sh'):
        path = self.root / name
        path.write_text('#!' + interpreter + '\n' + body + '\n')
        path.chmod(0o755)

    def run_probe(self, name):
        return subprocess.run(['bash', str(self.root / name)], env=self.env,
                              capture_output=True, text=True, timeout=5)

    def test_daemon_inspection_timeout_is_propagated(self):
        self.command('timeout', 'echo "$*" >> "$PROBE_FIXTURE/calls"; exit 124')
        self.command('vm', 'printf "{}\\n"')
        for script in ('check-native-stack.sh', 'verify.sh'):
            with self.subTest(script=script):
                result = self.run_probe(script)
                self.assertNotEqual(result.returncode, 0)
                self.assertTrue((self.root / 'calls').exists(), result.stderr)
                self.assertIn('30s', (self.root / 'calls').read_text())
                (self.root / 'calls').unlink()

    def test_firmware_request_uses_remaining_budget_and_rejects_late_success(self):
        self.command('timeout', 'echo "$*" >> "$PROBE_FIXTURE/calls"; shift 2; exec "$@"')
        self.command('vm', 'echo 5 > "$PROBE_FIXTURE/clock"; printf \'{"Version":"BF-25.10-20"}\\n\'')
        result = self.run_probe('verify-firmware.sh')
        self.assertEqual(result.returncode, 1)
        self.assertIn('did not expose BMC_Firmware within 5s', result.stderr)
        self.assertIn('--kill-after=1s 5s', (self.root / 'calls').read_text())

    def test_attachment_failure_stops_at_first_failed_observation(self):
        self.command('timeout', 'shift 2; exec "$@"')
        self.command('vm', '''import json, sys
args = sys.argv[1:]
if args[0] == 'network':
    print(json.dumps({'network': {'name': args[-1], 'namespace_pid': 1}}))
else:
    print('NAME STATE')
    for n in range(10): print('nico-local-dpf-' + str(n), 'running')
''', '/usr/bin/python3')
        self.command('kubectl', '''import os, pathlib, sys
args = ' '.join(sys.argv[1:])
if 'rollout' in args: pass
elif 'CARBIDE_STATIC_PXE_URL' in args: print('http://192.168.51.201:8080')
elif 'spec.type' in args: print('LoadBalancer')
elif 'externalTrafficPolicy' in args: print('Local')
elif 'site-config-files' in args:
    print('tpm_required = false\\nuse_vpc_vrf_loopback = true\\n[dpf.deployments.bf3]')
    print('bfb_url = "http://nico-pxe-external.nico-system.svc.cluster.local:8080/public/blobs/internal/dpu-image/layers/' + 'a' * 64 + '/disk.bfb"')
elif 'get pods' in args: print('test-pod')
elif 'network-status' in args:
    with (pathlib.Path(os.environ['PROBE_FIXTURE']) / 'attachments').open('a') as output: output.write('observed\\n')
    print('[]')
else: raise SystemExit('unexpected fixture command: ' + args)
''', '/usr/bin/python3')
        result = self.run_probe('verify.sh')
        self.assertEqual(result.returncode, 1, result.stderr)
        self.assertEqual((self.root / 'attachments').read_text(), 'observed\n')


if __name__ == '__main__':
    unittest.main()
