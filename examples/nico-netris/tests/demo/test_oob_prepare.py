# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import base64
from pathlib import Path
import re
import runpy
import unittest
from unittest.mock import patch

PREPARE = Path(__file__).resolve().parents[1] / 'netris-offline/prepare.py'


class OOBPrepareTests(unittest.TestCase):
    def staged_network(self, *options):
        with patch('sys.argv', [str(PREPARE), *options]), patch('subprocess.run') as run:
            runpy.run_path(str(PREPARE), run_name='__main__')
        payload = run.call_args.kwargs['input'].decode()
        match = re.search(r"controller-network.sh <<'PAYLOAD'\n([^\n]+)\nPAYLOAD", payload)
        return base64.b64decode(match[1]).decode(), payload

    def test_oob_adds_bmc_subnet_without_new_gateway(self):
        script = (PREPARE.parents[2] / 'netris-controller/build/configure-network.sh').read_text()
        self.assertIn('addresses: [192.168.50.2/24]', script)
        self.assertEqual(script.count('via:'), 1)
        self.assertIn('via: 192.168.50.1', script)

    def test_management_address_is_outside_dynamic_allocation(self):
        script = (PREPARE.parents[2] / 'netris-controller/build/configure-network.sh').read_text()
        address = re.search(r'192\.168\.50\.([0-9]+)/24', script)
        self.assertIsNotNone(address)
        self.assertIn(int(address[1]), range(2, 5))
        self.assertNotIn('192.168.50.10/24', script)

    def test_standalone_offline_test_checks_canonical_address(self):
        script, _ = self.staged_network()
        self.assertIn("'192.168.50.2/24'", script)
        self.assertNotIn('netplan apply', script)
        self.assertNotIn('systemctl restart', script)
        self.assertNotIn('10.78.0.10', script)

    def test_helper_refresh_does_not_apply_network_or_restart(self):
        _, payload = self.staged_network('--oob', '--helpers-only')
        self.assertNotIn('bash /var/lib/netris-enrollment/controller-network.sh', payload)

    def test_cached_image_receives_current_readiness_predicate(self):
        _, payload = self.staged_network('--helpers-only')
        match = re.search(r"/ready.sh <<'PAYLOAD'\n([^\n]+)\nPAYLOAD", payload)
        self.assertIsNotNone(match)
        source = PREPARE.parents[2] / 'netris-controller/build/ready.sh'
        self.assertEqual(base64.b64decode(match[1]), source.read_bytes())
        self.assertIn('install -m 0755 /var/lib/netris-enrollment/ready.sh /usr/local/libexec/netris/ready.sh', payload)

    def test_management_dns_is_staged_and_configured_before_bootstrap(self):
        script, payload = self.staged_network('--oob')
        match = re.search(r"configure-management-dns.py <<'PAYLOAD'\n([^\n]+)\nPAYLOAD", payload)
        self.assertIsNotNone(match)
        self.assertEqual(base64.b64decode(match[1]),
                         (PREPARE.parents[2] / 'configure-management-dns.py').read_bytes())
        image_script = (PREPARE.parents[2] / 'netris-controller/build/configure-network.sh').read_text()
        self.assertIn('python3 /usr/local/libexec/netris/configure-management-dns.py', image_script)
        self.assertNotIn('systemctl restart', script)

    def test_cached_controller_can_receive_license_service_without_building(self):
        _, payload = self.staged_network('--helpers-only', '--license-on-boot')
        self.assertIn('systemctl enable netris-license.service', payload)
        self.assertIn('/usr/local/libexec/netris/apply-license.py', payload)
        self.assertNotIn('systemctl restart netris-bootstrap', payload)
        self.assertNotIn('bash /var/lib/netris-enrollment/controller-network.sh', payload)
