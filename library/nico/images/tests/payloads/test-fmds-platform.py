#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Execute the library's FMDS probes against an ARM-only registry fixture."""
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


TEST_DIR = Path(__file__).resolve().parent
SCRIPTS = (TEST_DIR.parents[1] / "build" / "provision.sh", TEST_DIR / "test.sh")


class FMDSPlatformTest(unittest.TestCase):
    def probe(self, script, host_platform, result=0, ip_state="executable"):
        # Isolate the actual Docker invocation without running provisioning or
        # starting a VM. Shell expansion and exit-status handling remain real.
        commands = [line[line.index("docker run "):]
                    for line in script.read_text().replace("\\\n", " ").splitlines()
                    if "docker run " in line and "carbide-fmds" in line]
        self.assertEqual(len(commands), 1, f"expected one FMDS probe in {script}")
        with tempfile.TemporaryDirectory() as directory:
            docker = Path(directory) / "docker"
            docker.write_bytes((TEST_DIR / "testdata" / "fmds-platform" / "docker").read_bytes())
            docker.chmod(0o700)
            env = dict(os.environ, PATH=f"{directory}:{os.environ['PATH']}",
                       registry="localhost:32000/nico", NICO_IMAGE_TAG="nico-local",
                       FMDS_TEST_HOST_PLATFORM=host_platform,
                       FMDS_TEST_RESULT=str(result), FMDS_TEST_IP_STATE=ip_state)
            env.pop("DOCKER_DEFAULT_PLATFORM", None)
            return subprocess.run(["sh", "-ec", commands[0]], env=env,
                                  capture_output=True, text=True, timeout=10)

    def test_arm_payload_on_amd64_builder(self):
        for script in SCRIPTS:
            with self.subTest(script=script.name):
                result = self.probe(script, "linux/amd64")
                self.assertEqual(result.returncode, 0, result.stderr)
                self.assertEqual(result.stdout.strip(), "selected linux/arm64")

    def test_arm_payload_on_arm64_builder(self):
        for script in SCRIPTS:
            with self.subTest(script=script.name):
                result = self.probe(script, "linux/arm64")
                self.assertEqual(result.returncode, 0, result.stderr)

    def test_container_failure_is_not_hidden(self):
        for script in SCRIPTS:
            with self.subTest(script=script.name):
                result = self.probe(script, "linux/amd64", result=42)
                self.assertEqual(result.returncode, 42, result.stderr)

    def test_missing_or_nonexecutable_ip_fails(self):
        for script in SCRIPTS:
            for ip_state in ("missing", "nonexecutable"):
                with self.subTest(script=script.name, ip_state=ip_state):
                    result = self.probe(script, "linux/amd64", ip_state=ip_state)
                    self.assertNotEqual(result.returncode, 0)


if __name__ == "__main__":
    unittest.main()
