# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

import pathlib
import unittest

import yaml


EXAMPLE = pathlib.Path(__file__).resolve().parents[2]


class DualUplinkTest(unittest.TestCase):
    def test_links_are_separate_and_existing_identities_are_preserved(self):
        stack = yaml.safe_load((EXAMPLE / "vm.yaml").read_text())
        tor = stack["vms"]["nico-local-dpf-tor"]["nics"]
        self.assertEqual(len(tor), 6)
        addresses = []
        for number in range(1, 4):
            with self.subTest(number=number):
                dpu = stack["vms"][f"nico-local-dpf-dpu-{number}"]
                expected = [
                    ("nico-local-dpf-oob-underlay", f"02:00:00:0{number}:00:03"),
                    (f"nico-local-dpf-uplink-{number}", f"52:54:00:20:00:2{number}"),
                    (f"nico-local-dpf-host-link-{number}", f"52:54:00:21:00:2{number}"),
                    (f"nico-local-dpf-uplink-{number}b", f"52:54:00:22:00:2{number}"),
                ]
                self.assertEqual([(nic["network"], nic["mac"]) for nic in dpu["nics"]], expected)
                # No config-drive environment changes: these require recreation
                # of a retained VM. The image maps its existing factory identity.
                self.assertNotIn("DPU_SECOND_UPLINK_MAC", dpu["env"])
                for index, suffix, mac in ((number - 1, "", f"52:54:00:30:00:0{number}"),
                                           (number + 2, "b", f"52:54:00:30:00:1{number}")):
                    network = f"nico-local-dpf-uplink-{number}{suffix}"
                    self.assertEqual(tor[index], {"network": network, "mac": mac})
                    self.assertEqual(stack["networks"][network]["mtu"], 9216)
                    endpoints = [name for name, vm in stack["vms"].items()
                                 if any(nic["network"] == network for nic in vm.get("nics", []))]
                    self.assertEqual(sorted(endpoints), [f"nico-local-dpf-dpu-{number}", "nico-local-dpf-tor"])
                addresses.extend(nic["mac"] for nic in dpu["nics"])
        addresses.extend(nic["mac"] for nic in tor)
        self.assertEqual(len(addresses), len(set(addresses)))


if __name__ == "__main__":
    unittest.main()
