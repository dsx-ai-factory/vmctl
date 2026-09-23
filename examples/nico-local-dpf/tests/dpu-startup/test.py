#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0

"""Exercise the image's first-boot entrypoint before hardware discovery."""

import os
from pathlib import Path
import subprocess
import tempfile
import textwrap
import unittest


EXAMPLE = Path(__file__).resolve().parents[2]


class DPUStartupTests(unittest.TestCase):
    def setUp(self):
        temporary = tempfile.TemporaryDirectory(prefix="nico-dpu-startup-")
        self.addCleanup(temporary.cleanup)
        self.root = Path(temporary.name)
        recipe = (EXAMPLE / "dpu/Image.pkr.hcl").read_text()
        start = recipe.index('destination = "/tmp/vm-first-boot"')
        body = recipe[start:].split("content     = <<-SCRIPT\n", 1)[1]
        body = textwrap.dedent(body.split("\n    SCRIPT", 1)[0])
        body = body.replace("$${", "${")
        for path in ("/etc/vm", "/usr/local/libexec"):
            (self.root / path.lstrip("/")).mkdir(parents=True)
            body = body.replace(path, str(self.root / path.lstrip("/")))
        body = body.replace("/dev/console", str(self.root / "console"))
        self.entrypoint = self.root / "first-boot"
        self.entrypoint.write_text(body)
        (self.root / "etc/vm/nico-local-defaults").write_text("DPU_CONTROL_MODE=dpf\n")
        (self.root / "etc/vm/environment").write_text(
            "VM_SSH_AUTHORIZED_KEY='ssh-ed25519 fixture-only'\n"
        )
        self.libexec = self.root / "usr/local/libexec"
        # End the fixture at discovery; no guest or host networking is touched.
        (self.libexec / "vm-interface-discovery").write_text(
            'printf "%s\\n" discovery >>"$STARTUP_LOG"\nexit 0\n'
        )
        self.log = self.root / "startup.log"

    def run_startup(self, installer_status):
        installer = self.libexec / "vm-library-authorize-key"
        installer.write_text(
            "#!/bin/sh\nset -eu\n"
            f'. "{self.root}/etc/vm/environment"\n'
            'printf "authorize %s\\n" "$VM_SSH_AUTHORIZED_KEY" >>"$STARTUP_LOG"\n'
            f"exit {installer_status}\n"
        )
        installer.chmod(0o755)
        return subprocess.run(
            ["sh", str(self.entrypoint)],
            env={**os.environ, "STARTUP_LOG": str(self.log)},
            capture_output=True,
            text=True,
            timeout=5,
            check=False,
        )

    def test_installs_runtime_key_before_network_discovery(self):
        result = self.run_startup(0)
        self.assertEqual(result.returncode, 0, result.stderr)
        self.assertEqual(
            self.log.read_text().splitlines(),
            ["authorize ssh-ed25519 fixture-only", "discovery"],
        )

    def test_key_installation_failure_stops_startup(self):
        result = self.run_startup(42)
        self.assertEqual(result.returncode, 42, result.stderr)
        self.assertEqual(
            self.log.read_text().splitlines(), ["authorize ssh-ed25519 fixture-only"]
        )
        self.assertEqual(
            (self.root / "console").read_text(), "VM-BEHAVIORAL-DPU/1 ERROR\n"
        )


if __name__ == "__main__":
    unittest.main()
