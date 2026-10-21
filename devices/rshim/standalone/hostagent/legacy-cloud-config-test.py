#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import importlib.util
import pathlib
import unittest

spec = importlib.util.spec_from_file_location('legacy_cloud', pathlib.Path(__file__).with_name('legacy-cloud-config.py'))
module = importlib.util.module_from_spec(spec)
spec.loader.exec_module(module)


class LegacyCloudConfigTest(unittest.TestCase):
    def test_removes_only_the_known_unsupported_debug_block(self):
        prefix = '#cloud-config\n'
        suffix = '''users:
  - name: ubuntu
    passwd: '!'
write_files:
  - path: /opt/dpf/join.sh
    permissions: "0755"
    content: |
      # Preserve literal quoting and bootstrap data byte for byte.
      kubeadm join test.invalid:6443 --token fixture-only
'''
        self.assertEqual(module.normalize(prefix + 'debug:\n  verbose: true\n' + suffix),
                         prefix + suffix)

    def test_unknown_or_ambiguous_template_is_rejected(self):
        for text in ('#cloud-config\n', '#cloud-config\ndebug: true\n',
                     '#cloud-config\ndebug:\n  verbose: false\n',
                     '#cloud-config\ndebug:\n  verbose: true\ndebug:\n  verbose: true\n'):
            with self.subTest(text=text), self.assertRaisesRegex(
                    ValueError, 'expected exactly one legacy debug block'):
                module.normalize(text)


if __name__ == '__main__':
    unittest.main()
