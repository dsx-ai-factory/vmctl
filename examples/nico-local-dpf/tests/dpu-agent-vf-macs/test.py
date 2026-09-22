#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Run the agent command with a fake binary and real generated-config arguments."""
import json
import os
from pathlib import Path
import shlex
import subprocess
import tempfile

example = Path(__file__).resolve().parents[2]
dropin = Path(os.environ.get("NICO_LOCAL_MAC_DROPIN", example / "dpu/20-mlx5-vf-macs.conf"))
commands = [line.removeprefix("ExecStart=") for line in dropin.read_text().splitlines()
            if line.startswith("ExecStart=") and line != "ExecStart="]
assert len(commands) == 1
with tempfile.TemporaryDirectory() as directory:
    root = Path(directory)
    binary = root / "dpuagent"
    binary.write_text("#!/usr/bin/env python3\nimport json,sys\nprint(json.dumps(sys.argv[1:]))\n")
    binary.chmod(0o755)
    config = root / "dpuagent.conf"
    original = "--zero-trust-mode --dpu-name test-dpu --bootstrap-kubeconfig /etc/dpf/bootstrap.conf"
    config.write_text(original + "\n")
    args = shlex.split(commands[0])
    args[-1] = args[-1].replace("/opt/dpf/dpuagent.conf", str(config)).replace("/opt/dpf/dpuagent", str(binary))
    output = subprocess.run(args, check=True, capture_output=True, text=True)
    actual = json.loads(output.stdout)
    assert actual == ["--skip-vf-mac", "--skip-sf-config", *shlex.split(original)], actual
    assert config.read_text() == original + "\n"
print("DPF retains generated provisioning arguments and delegates VF MAC assignment and native SF creation to the device and DPU OS")
