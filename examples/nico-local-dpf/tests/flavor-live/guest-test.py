#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Read-only checks of an applied DPUFlavor, using real OS and OVS state.

Run as root inside a deployed DPU with the flavor spec JSON as first argument.
These checks deliberately fail when provisioning has not reached that feature.
Stored DOCA settings alone do not establish a working DOCA packet path.
"""
import json
import pathlib
import re
import stat
import subprocess
import sys
import unittest

flavor = json.loads(pathlib.Path(sys.argv.pop(1)).read_text())


class AppliedFlavorTests(unittest.TestCase):
    def command(self, *args):
        result = subprocess.run(args, text=True, stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, timeout=30)
        self.assertEqual(result.returncode, 0, f"{args}:\n{result.stdout}")
        return result.stdout.strip()

    def test_ovs_doca_requests(self):
        expected = {"doca-init": "false", "dpdk-init": "false",
                    "hw-offload": "false", "pmd-quiet-idle": "true",
                    "max-idle": "20000", "max-revalidator": "5000"}
        for key, value in expected.items():
            with self.subTest(key=key):
                self.assertEqual(self.command("ovs-vsctl", "get", "Open_vSwitch", ".",
                                              "other_config:" + key).strip('"'), value)
        self.assertEqual(self.command("ovs-vsctl", "--if-exists", "get", "Open_vSwitch", ".",
                                      "other_config:default-datapath-type").strip('"'), "system")

    def test_native_uplinks_and_transport(self):
        for name in ("p0", "p1"):
            with self.subTest(name=name):
                path = pathlib.Path("/sys/class/net") / name
                self.assertIn("mlx5_core", str((path / "device/driver").resolve()))
                self.assertEqual(self.command("ovs-vsctl", "get", "Interface", name, "type"), "system")
                self.assertEqual(self.command("ovs-vsctl", "get", "Interface", name, "mtu_request"), "9216")
                self.assertEqual(self.command("ovs-vsctl", "get", "Port", name,
                                              "external_ids:dpf-type").strip('"'), "physical")
                # A row can exist even when the backend failed to attach it.
                self.assertEqual(self.command("ovs-vsctl", "get", "Interface", name, "error"), "[]")
                self.assertGreater(int(self.command("ovs-vsctl", "get", "Interface", name, "ofport")), 0)
                self.assertTrue((pathlib.Path("/sys/class/net") / (name + "virt")).exists())

    def test_ovs_bridges(self):
        for name in ("br-sfc", "br-hbn", "br-vpc", *(f"br-vf{i}" for i in range(14))):
            with self.subTest(name=name):
                self.assertEqual(self.command("ovs-vsctl", "get", "Bridge", name, "datapath_type"), "system")
                mode = "secure" if name in ("br-sfc", "br-hbn") else "standalone"
                self.assertEqual(self.command("ovs-vsctl", "get", "Bridge", name, "fail_mode"), mode)

    def test_ovn_encapsulation_address(self):
        addresses = json.loads(self.command("ip", "-j", "-4", "addr", "show", "dev", "oob_net0"))
        ips = [a["local"] for interface in addresses for a in interface["addr_info"]
               if a.get("scope") == "global"]
        self.assertEqual(len(ips), 1)
        self.assertEqual(self.command("ovs-vsctl", "get", "Open_vSwitch", ".",
                                      "external_ids:ovn-encap-ip").strip('"'), ips[0])

    def test_doca_runtime(self):
        self.assertEqual(self.command("systemctl", "is-active", "ovs-vswitchd.service"), "active")
        self.assertIn("DOCA", self.command("ovs-vswitchd", "--version"))
        self.assertEqual(self.command("ovs-vsctl", "get", "Open_vSwitch", ".", "dpdk_initialized"), "true")
        self.assertGreaterEqual(int(pathlib.Path("/proc/sys/vm/nr_hugepages").read_text()), 512)

    def test_grub_parameters(self):
        active = pathlib.Path("/proc/cmdline").read_text().split()
        for parameter in flavor.get("grub", {}).get("kernelParameters", []):
            self.assertIn(parameter, active)


def config_case(config):
    def test(self):
        self.assertEqual(config["operation"], "override", "extend test for other operations")
        path = pathlib.Path(config["path"])
        self.assertEqual(path.read_text(), config["raw"])
        self.assertEqual(stat.S_IMODE(path.stat().st_mode), int(config["permissions"], 8))
    return test


for config in flavor.get("configFiles", []):
    name = re.sub(r"[^a-zA-Z0-9]", "_", config["path"])
    setattr(AppliedFlavorTests, "test_config" + name, config_case(config))

if __name__ == "__main__":
    unittest.main(verbosity=2)
