#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import io
import pathlib
import unittest
import uuid
from unittest import mock

spec = importlib.util.spec_from_file_location('serial_boot', pathlib.Path(__file__).with_name('serial-boot-id.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class SerialBootTest(unittest.TestCase):
    def test_bootstrap_check_requires_valid_config_and_every_enabled_service(self):
        nonce = uuid.UUID('cd70ed55-a7d0-4f60-8bf8-558fe80c3ff0')
        boot = uuid.UUID('bbadfbbf-533b-4573-8451-4d2bfa8590cb')
        for status in (0, 1):
            replies = [b'fixture login: ', b'Password: ', b'fixture$ ',
                       f'\r\nRSHIM_PREP_{nonce.hex}_{status}\r\n'.encode(),
                       f'\r\nRSHIM_BOOT_{nonce.hex}_{boot}\r\n'.encode(), b'fixture login: ']
            sent = bytearray()

            def write(fd, data):
                sent.extend(data)
                return len(data)

            with self.subTest(status=status), \
                    mock.patch.object(module.sys, 'argv', ['serial-boot-id.py', '--check-bootstrap']), \
                    mock.patch.object(module.uuid, 'uuid4', return_value=nonce), \
                    mock.patch.object(module.os, 'open', return_value=123), \
                    mock.patch.object(module.os, 'read', side_effect=replies), \
                    mock.patch.object(module.os, 'write', side_effect=write), \
                    mock.patch.object(module.os, 'close') as close, \
                    mock.patch.object(module.select, 'select', return_value=([123], [123], [])), \
                    mock.patch.object(module.sys, 'stdout', new_callable=io.StringIO) as output:
                if status:
                    with self.assertRaisesRegex(RuntimeError, 'bootstrap is not configured; exit code: 1'):
                        module.main()
                    self.assertNotIn(b'RSHIM_BOOT', sent)
                    self.assertEqual(output.getvalue(), '')
                else:
                    module.main()
                    self.assertEqual(output.getvalue(), str(boot) + '\n')
            self.assertIn(b'cloud-init schema --config-file', sent)
            self.assertIn(b'for unit in bootstrap-dpf.service kubeadm-join.service netplan-apply.service vfmac.service;', sent)
            self.assertIn(b'systemctl is-enabled --quiet "$unit"', sent)
            self.assertNotIn(b'cloud-init status --wait', sent)
            close.assert_called_once_with(123)

    def test_failed_cloud_init_preserves_exit_code_and_collects_detail_before_closing(self):
        nonce = uuid.UUID('cd70ed55-a7d0-4f60-8bf8-558fe80c3ff0')
        replies = [
            b'fixture login: ', b'Password: ', b'fixture$ ',
            f'\r\nRSHIM_CLOUD_{nonce.hex}_2\r\n'.encode(),
            f'status: done\r\nRSHIM_DETAIL_{nonce.hex}_DONE\r\n'.encode(),
        ]
        sent = bytearray()

        def write(fd, data):
            sent.extend(data)
            return len(data)

        with mock.patch.object(module.sys, 'argv', ['serial-boot-id.py', '--wait-cloud-init']), \
                mock.patch.object(module.uuid, 'uuid4', return_value=nonce), \
                mock.patch.object(module.os, 'open', return_value=123), \
                mock.patch.object(module.os, 'read', side_effect=replies), \
                mock.patch.object(module.os, 'write', side_effect=write), \
                mock.patch.object(module.os, 'close') as close, \
                mock.patch.object(module.select, 'select', return_value=([123], [123], [])), \
                mock.patch.object(module.sys, 'stdout', new_callable=io.StringIO) as output:
            with self.assertRaisesRegex(RuntimeError, 'cloud-init did not finish successfully; exit code: 2'):
                module.main()
        self.assertIn(b'cloud-init status --long;', sent)
        self.assertIn(b'timeout 120 cloud-init status --wait;', sent)
        self.assertIn(b'systemctl list-jobs --no-pager;', sent)
        self.assertIn(b"printf '\\nRSHIM_DETAIL_%s_DONE\\n'", sent)
        self.assertNotIn(b'RSHIM_BOOT', sent)
        self.assertEqual(output.getvalue(), '')
        close.assert_called_once_with(123)


if __name__ == '__main__':
    unittest.main()
