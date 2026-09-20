#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Exercise ARM routing-test orchestration and its failure boundaries."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


TEST_DIR = Path(__file__).resolve().parent


class FMDSRoutingTest(unittest.TestCase):
    def probe(self, arch="x86_64", failure="", kernel="aarch64"):
        with tempfile.TemporaryDirectory() as directory:
            work = Path(directory)
            vm = work / "vm"
            vm.write_bytes((TEST_DIR / "testdata" / "fmds-routing" / "vm").read_bytes())
            vm.chmod(0o700)
            calls = work / "calls"
            ip_calls = work / "ip-calls"
            env = dict(os.environ, VM_LIBRARY_TEST_VM_BINARY=str(vm),
                       VM_LIBRARY_TEST_STATE_DIR="/fixture/state",
                       NICO_LIBRARY_ARCH=arch, FMDS_TEST_FAILURE=failure,
                       FMDS_TEST_KERNEL=kernel, FMDS_TEST_CALLS=str(calls),
                       FMDS_TEST_IP_CALLS=str(ip_calls))
            result = subprocess.run(["bash", str(TEST_DIR / "check-fmds-routing.sh")],
                                    env=env, capture_output=True, text=True, timeout=10)
            events = ([json.loads(line) for line in calls.read_text().splitlines()]
                      if calls.exists() else [])
            queries = ip_calls.read_text().splitlines() if ip_calls.exists() else []
            return result, events, queries

    def test_x86_payload_uses_exported_image_on_arm_guest(self):
        result, events, queries = self.probe()
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertCountEqual(events, ["kernel", "pull", "save", "load", "run"])
        self.assertEqual(events[0], "kernel")
        self.assertEqual(events[-1], "run")
        self.assertEqual(queries, ["rule show", "route show table 100"])

    def test_arm_payload_reuses_its_arm_guest(self):
        result, events, queries = self.probe(arch="aarch64")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(events, ["kernel", "pull", "run"])
        self.assertEqual(queries, ["rule show", "route show table 100"])

    def test_wrong_kernel_fails_before_loading_or_running_image(self):
        for arch in ("x86_64", "aarch64"):
            with self.subTest(arch=arch):
                result, events, queries = self.probe(arch=arch, kernel="x86_64")
                self.assertNotEqual(result.returncode, 0)
                self.assertEqual(events, ["kernel"])
                self.assertEqual(queries, [])

    def test_pull_export_and_import_failures_are_terminal(self):
        for failure in ("pull", "save", "load"):
            with self.subTest(failure=failure):
                result, events, queries = self.probe(failure=failure)
                self.assertEqual(result.returncode, 42, result.stderr)
                self.assertNotIn("run", events)
                self.assertEqual(queries, [])

    def test_each_routing_failure_propagates_on_both_paths(self):
        for arch in ("x86_64", "aarch64"):
            for failure in ("rule", "route"):
                with self.subTest(arch=arch, failure=failure):
                    result, _, queries = self.probe(arch=arch, failure=failure)
                    self.assertEqual(result.returncode, 42, result.stderr)
                    expected = ["rule show"]
                    if failure == "route":
                        expected.append("route show table 100")
                    self.assertEqual(queries, expected)

    def test_unsupported_architecture_does_not_run_a_vm_command(self):
        result, events, queries = self.probe(arch="unknown")
        self.assertNotEqual(result.returncode, 0)
        self.assertEqual(events, [])
        self.assertEqual(queries, [])


if __name__ == "__main__":
    unittest.main()
