# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
import pathlib
import subprocess
import unittest
from unittest.mock import patch

import guest


class StopAfterSwitchdev(Exception):
    pass


class SteeringMode(unittest.TestCase):
    def test_each_pf_selects_dmfs_before_switchdev(self):
        devices = [pathlib.Path('/sys/bus/pci/devices/0000:01:00.0'),
                   pathlib.Path('/sys/bus/pci/devices/0000:02:00.0')]
        modes = {}

        def devlink(*args):
            if args[:4] == ('devlink', 'dev', 'param', 'set'):
                self.assertEqual(args[5:], ('name', 'flow_steering_mode', 'value', 'dmfs', 'cmode', 'runtime'))
                modes[args[4]] = 'dmfs'
            elif args[:4] == ('devlink', 'dev', 'eswitch', 'set'):
                if modes.get(args[4]) != 'dmfs':
                    raise subprocess.CalledProcessError(1, args, stderr='unsupported default steering mode')
            return ''

        with patch.object(guest, 'pfs', return_value=devices), \
             patch.object(pathlib.Path, 'write_text'), \
             patch.object(pathlib.Path, 'exists', return_value=False), \
             patch.object(guest, 'run', side_effect=devlink), \
             patch.object(guest, 'native_port', side_effect=StopAfterSwitchdev):
            with self.assertRaises(StopAfterSwitchdev):
                guest.configure_dpu(1, 3)
        self.assertEqual(set(modes), {'pci/'+p.name for p in devices})


if __name__ == '__main__':
    unittest.main()
