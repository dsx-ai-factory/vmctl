#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Exercise package-cache cleanup without accessing the host package manager."""
import json
import os
from pathlib import Path
import subprocess
import tempfile
import unittest


TEST_DIR = Path(__file__).resolve().parent
SCRIPT = TEST_DIR.parents[1] / "build" / "clean-apt-cache.sh"
LOCKED = "E: Could not get lock /var/cache/apt/archives/lock. It is held by process 2575 (unattended-upgr)"


class CleanupTest(unittest.TestCase):
    def run_cleanup(self, results):
        with tempfile.TemporaryDirectory() as directory:
            root = Path(directory)
            state_path = root / "state.json"
            state_path.write_text(json.dumps({"results": results, "attempts": 0, "sleeps": []}))
            fixture = TEST_DIR / "testdata" / "apt-cache" / "command"
            for name in ("apt-get", "sleep"):
                command = root / name
                command.write_bytes(fixture.read_bytes())
                command.chmod(0o700)
            env = dict(os.environ, APT_CACHE_FIXTURE=str(root),
                       PATH=str(root) + os.pathsep + os.environ["PATH"])
            result = subprocess.run(["sh", str(SCRIPT)], env=env,
                                    capture_output=True, text=True, timeout=15)
            return result, json.loads(state_path.read_text())

    def test_success_does_not_wait(self):
        result, state = self.run_cleanup([(0, "cleaned")])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(result.stdout, "cleaned\n")
        self.assertEqual(result.stderr, "")
        self.assertEqual(state["attempts"], 1)
        self.assertEqual(state["sleeps"], [])

    def test_lock_release_allows_cleanup(self):
        result, state = self.run_cleanup([(100, LOCKED), (100, LOCKED), (0, "")])
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(state["attempts"], 3)
        self.assertEqual(state["sleeps"], [5, 5])
        self.assertEqual(result.stderr, "".join(
            f"{LOCKED}\nwarning: APT cache is locked (attempt {attempt}/61); retrying in 5s\n"
            for attempt in (1, 2)))

    def test_lock_wait_is_bounded_and_preserves_exit_status(self):
        result, state = self.run_cleanup([(100, LOCKED)])
        self.assertEqual(result.returncode, 100)
        self.assertEqual(state["attempts"], 61)
        self.assertEqual(state["sleeps"], [5] * 60)
        self.assertTrue(result.stderr.endswith(
            f"{LOCKED}\nAPT cache cleanup failed after 61 attempts\n"))

    def test_other_errors_fail_without_waiting(self):
        for status, message in [(100, "E: Could not open lock file /var/cache/apt/archives/lock - Permission denied"),
                                (17, "E: fixture disk error")]:
            with self.subTest(status=status):
                result, state = self.run_cleanup([(status, message)])
                self.assertEqual(result.returncode, status)
                self.assertEqual(result.stderr, message + "\n")
                self.assertEqual(state["attempts"], 1)
                self.assertEqual(state["sleeps"], [])


if __name__ == "__main__":
    unittest.main()
