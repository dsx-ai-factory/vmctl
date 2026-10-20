# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES.
# SPDX-License-Identifier: Apache-2.0
"""Management certificates must not follow hosted DPU VIPs."""
import importlib.util
import os
from pathlib import Path
import tempfile
import unittest
from unittest.mock import patch

BUILD = Path(__file__).resolve().parents[2] / 'nico-controller/build'
spec = importlib.util.spec_from_file_location('image_startup', BUILD / 'startup.py')
startup = importlib.util.module_from_spec(spec)
spec.loader.exec_module(startup)


class ManagementIdentityTests(unittest.TestCase):
    def setup_files(self, root):
        directory = root / 'var/snap/microk8s/current'
        (directory / 'certs').mkdir(parents=True)
        (directory / 'args').mkdir()
        template = directory / 'certs/csr.conf.template'
        template.write_text('[ req ]\nsubjectAltName = @alt_names\n[ alt_names ]\n'
                            'DNS.1 = kubernetes\nDNS.5 = kubernetes.default.svc.cluster.local\n'
                            'IP.1 = 127.0.0.1\nIP.2 = 10.152.183.1\n#MOREIPS\n'
                            '[ v3_ext ]\nsubjectAltName = @alt_names\n')
        args = directory / 'args/kube-apiserver'
        args.write_text('--secure-port=16443\n--bind-address=0.0.0.0\n'
                        '--advertise-address=10.0.2.15\n')
        return template, args

    def test_hosted_vip_changes_cannot_change_rendered_certificate_identity(self):
        with tempfile.TemporaryDirectory() as temp, patch.dict(
                os.environ, NICO_DPF_K8S_API_VIP='192.168.50.250'):
            root = Path(temp)
            template, args = self.setup_files(root)
            startup.configure_identity(root)
            # MicroK8s substitutes the current host addresses at #MOREIPS.
            # Both VIP states must render identically, including after reboot.
            without_vip = template.read_text().replace('#MOREIPS', 'IP.4 = 192.168.50.250')
            with_vip = template.read_text().replace(
                '#MOREIPS', 'IP.4 = 192.168.50.250\nIP.5 = 192.168.50.232')
            self.assertEqual(without_vip, with_vip)
            self.assertNotIn('192.168.50.232', with_vip)
            for identity in ('IP.1 = 127.0.0.1', 'IP.2 = 10.152.183.1',
                             'IP.3 = 192.168.50.250', 'DNS.6 = nico-control-plane',
                             'DNS.1 = kubernetes'):
                self.assertIn(identity, with_vip)
            self.assertIn('--bind-address=0.0.0.0', args.read_text())
            self.assertEqual(args.read_text().count('--advertise-address='), 1)
            self.assertIn('--advertise-address=192.168.50.250', args.read_text())
            previous = (template.stat().st_mtime_ns, args.stat().st_mtime_ns)
            startup.configure_identity(root)
            self.assertEqual(previous, (template.stat().st_mtime_ns, args.stat().st_mtime_ns))

    def test_wrong_management_address_fails_before_mutation(self):
        with tempfile.TemporaryDirectory() as temp, patch.dict(
                os.environ, NICO_DPF_K8S_API_VIP='192.168.50.232'):
            root = Path(temp)
            template, args = self.setup_files(root)
            original = template.read_text(), args.read_text()
            with self.assertRaisesRegex(ValueError, 'must match OOB'):
                startup.configure_identity(root)
            self.assertEqual(original, (template.read_text(), args.read_text()))

    def test_unrecognized_template_fails_before_mutation(self):
        with tempfile.TemporaryDirectory() as temp, patch.dict(
                os.environ, NICO_DPF_K8S_API_VIP='192.168.50.250'):
            root = Path(temp)
            template, args = self.setup_files(root)
            template.write_text('[ alt_names ]\nIP.2 = 10.99.0.1\n')
            original = template.read_text(), args.read_text()
            with self.assertRaisesRegex(ValueError, 'unexpected MicroK8s'):
                startup.configure_identity(root)
            self.assertEqual(original, (template.read_text(), args.read_text()))
