#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Exercise a flavor against real vendor tools in a disposable DPU guest.

Input is the DPUFlavor spec serialized as JSON, not a replacement CLI. NV
queries are separate cases so one unsupported parameter does not hide others.
The bulk-write case follows DPF v26.4.0 operations/nvconfig's reset/set order.
Run only on a disposable device: these tests change mode and saved settings.
"""
import json
import pathlib
import subprocess
import sys
import re
import unittest

flavor = json.loads(pathlib.Path(sys.argv.pop(1)).read_text())
parameters = flavor["nvconfig"][0]["parameters"]
devices = ["0000:01:00.0", "0000:01:00.1"]


class FlavorTests(unittest.TestCase):
    def command(self, *args):
        result = subprocess.run(args, text=True, stdout=subprocess.PIPE,
                                stderr=subprocess.STDOUT, timeout=90)
        self.assertEqual(result.returncode, 0, f"{args}:\n{result.stdout}")
        return result.stdout

    def test_00_native_topology(self):
        for pci in devices:
            root = pathlib.Path("/sys/bus/pci/devices") / pci
            self.assertEqual((root / "driver").resolve().name, "mlx5_core")
        self.assertFalse(pathlib.Path("/sys/module/mlx5_ib").exists())

    def test_01_zero_trust(self):
        self.command("mst", "start")
        for pci in devices:
            self.command("mlxprivhost", "-d", pci, "r", "--disable_rshim",
                         "--disable_tracer", "--disable_counter_rd", "--disable_port_owner")
            self.assertIn("RESTRICTED", self.command("mlxprivhost", "-d", pci, "query"))

    def test_20_bulk_nvconfig(self):
        for pci in devices:
            self.command("mlxconfig", "-d", pci, "-y", "reset")
        for pci in devices:
            self.command("mlxconfig", "-d", pci, "-y", "set", *parameters)

    def test_21_saved_nvconfig(self):
        # MFT renders enum names plus their numeric value, e.g. True(1).
        values = {"True": "1", "False": "0", "ETH": "2"}
        for pci in devices:
            for parameter in parameters:
                with self.subTest(pci=pci, parameter=parameter):
                    name, wanted = parameter.split("=", 1)
                    output = self.command("mlxconfig", "-d", pci, "query", name)
                    line = next((line for line in output.splitlines()
                                 if line.strip().startswith(name + " ")), "")
                    self.assertTrue(line, output)
                    actual = line.split()[-1]
                    enum = re.search(r"\((\d+)\)$", actual)
                    self.assertEqual(enum.group(1) if enum else actual,
                                     values.get(wanted, wanted), output)

    def test_30_switchdev_discovery(self):
        for pci in devices:
            self.command("devlink", "dev", "eswitch", "set", "pci/" + pci, "mode", "switchdev")
        ports = json.loads(self.command("devlink", "-j", "port", "show"))["port"]
        for pci in devices:
            self.assertTrue(any(p.startswith("pci/" + pci + "/") for p in ports), pci)

    def test_31_multiport_configuration(self):
        for pci in devices:
            self.command("devlink", "dev", "param", "set", "pci/" + pci,
                         "name", "esw_multiport", "value", "true", "cmode", "runtime")
            result = json.loads(self.command("devlink", "-j", "dev", "param", "show",
                                             "pci/" + pci, "name", "esw_multiport"))
            self.assertIn('"value": true', json.dumps(result))

    def test_32_interrupt_capacity(self):
        for pci in devices:
            output = self.command("lspci", "-s", pci, "-vv")
            self.assertRegex(output, r"MSI-X:.*Count=228\b")

    def test_33_sf_capacity(self):
        for pci in devices:
            resource = json.loads(self.command("devlink", "-j", "resource", "show", "pci/" + pci))
            capacities = [r["size"] for r in resource["resources"]["pci/" + pci]
                          if r["name"] == "max_local_SFs"]
            self.assertEqual(capacities, [63], resource)


def query_case(setting):
    def test(self):
        name = setting.split("=", 1)[0]
        for pci in devices:
            output = self.command("mlxconfig", "-d", pci, "-e", "query", name)
            self.assertIn(name, output)
    return test


for setting in parameters:
    setattr(FlavorTests, "test_10_query_" + setting.split("=", 1)[0], query_case(setting))

if __name__ == "__main__":
    unittest.main(verbosity=2)
