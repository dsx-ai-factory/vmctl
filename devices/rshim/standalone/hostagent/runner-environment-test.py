#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Execute the actual guest launch scripts with external operations replaced."""
import os
import pathlib
import re
import subprocess
import unittest


class RunnerEnvironmentTest(unittest.TestCase):
    def launch_current_runner(self, filename):
        source = pathlib.Path(__file__).with_name(filename).read_text()
        guests = re.findall(r"<<'GUEST'(?: &)?\n(.*?)^GUEST$", source, re.M | re.S)
        self.assertTrue(guests, 'guest launch script is missing')
        # The upgrade script launches the old baseline first and current
        # validation last. Both scripts' final guest block runs the current
        # upstream binary, which checks NETUTILS_IMAGE during initialization.
        guest = guests[-1]
        boundary = r'''
set -- all
source() { DPF_VERSION=v26.4.0; }
cd() { :; }
helm() { :; }
kubectl() { :; }
install() { :; }
chmod() { :; }
bash() { :; }
python3() { :; }
function /tmp/dpf-e2e.test {
    if [[ -z ${NETUTILS_IMAGE:-} ]]; then
        printf 'NETUTILS_IMAGE env variable must be set\n' >&2
        return 2
    fi
    [[ $NETUTILS_IMAGE == 192.168.50.10:5000/rshim-tests/dpf-e2e-netutils:v26.4.0 ]]
    [[ $HELM_REGISTRY == oci://192.168.50.10:5000/rshim-tests ]]
    [[ $TAG == v26.4.0 ]]
    printf 'CURRENT_RUNNER_STARTED\n'
}
'''
        environment = dict(os.environ)
        environment.pop('NETUTILS_IMAGE', None)
        result = subprocess.run(
            ['bash', '-c', boundary + guest],
            env=environment, capture_output=True, text=True)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertIn('CURRENT_RUNNER_STARTED', result.stdout)

    def test_core_launch_supplies_required_image_environment(self):
        self.launch_current_runner('run-core.sh')

    def test_upgrade_launch_supplies_required_image_environment(self):
        self.launch_current_runner('run-upgrade.sh')


if __name__ == '__main__':
    unittest.main()
