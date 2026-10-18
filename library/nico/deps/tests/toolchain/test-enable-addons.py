#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Exercise add-on retries without a live cluster or upstream source changes."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


TEST_DIR = Path(__file__).resolve().parent
SCRIPT = TEST_DIR.parents[1] / "build" / "enable-addons.sh"
FIXTURES = TEST_DIR / "testdata" / "addons"


class AddonTest(unittest.TestCase):
    def run_addon(self, *, addon="registry", mode="recover", resources=()):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            state_path = root / "state.json"
            state_path.write_text(json.dumps({
                "mode": mode, "resources": list(resources), "enables": 0,
                "applies": 0, "calls": [],
            }))
            # Copy the executable fixture so the repository need not grant it
            # execute permission merely to run this host-only regression.
            command = root / "microk8s"
            command.write_bytes((FIXTURES / "microk8s").read_bytes())
            command.chmod(0o700)
            manifest = FIXTURES / "registry.yaml"
            original = manifest.read_bytes()
            env = dict(os.environ, ADDON_FIXTURE=str(root), TMPDIR=str(root),
                       VM_NICO_ADDON_RETRY_DELAY_SECONDS="0",
                       VM_NICO_REGISTRY_MANIFEST=str(manifest))
            result = subprocess.run(["sh", str(SCRIPT), str(command), addon],
                                    env=env, capture_output=True, text=True, timeout=10)
            state = json.loads(state_path.read_text())
            self.assertEqual(manifest.read_bytes(), original)
            self.assertEqual(sorted(p.name for p in root.iterdir()), ["microk8s", "state.json"])
            return result, state

    def test_false_success_and_partial_installs_are_repaired(self):
        for resources in [(), ("deployment",), ("deployment", "service", "pvc")]:
            with self.subTest(resources=resources):
                result, state = self.run_addon(resources=resources)
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(state["enables"], 2)
                self.assertEqual(state["applies"], 2)
                self.assertEqual(set(state["resources"]), {"deployment", "service", "pvc", "configmap"})

    def test_healthy_registry_is_not_reapplied(self):
        result, state = self.run_addon(addon="core/registry", resources=["deployment", "service", "pvc", "configmap"])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(state["enables"], 1)
        self.assertEqual(state["applies"], 0)

    def test_errors_and_missing_postconditions_exhaust_bounded_retries(self):
        for mode, status in [("apply-error", 17), ("missing-after-apply", 1)]:
            with self.subTest(mode=mode):
                result, state = self.run_addon(mode=mode)
                self.assertEqual(result.returncode, status, result.stderr)
                self.assertEqual(state["enables"], 5)
                self.assertEqual(state["applies"], 5)
                self.assertEqual(result.stderr.splitlines()[-1], "MicroK8s add-on registry failed after 5 attempts")

    def test_other_addons_keep_existing_retry_behavior(self):
        result, state = self.run_addon(addon="dns", mode="enable-error")
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(state["enables"], 3)
        self.assertEqual(state["applies"], 0)
        self.assertTrue(all(call == ["enable", "dns"] for call in state["calls"]))


if __name__ == "__main__":
    unittest.main()
