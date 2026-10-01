#!/usr/bin/env bash
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
set -euo pipefail
example_dir=$(cd -- "$(dirname -- "$0")/../.." && pwd)

# HBN discovers the default PID-qualified ovs-vswitchd control socket.
# An explicit unqualified --unixctl hides the daemon from its initializer.
python3 - "$example_dir/dpu/10-nico-software-ovs.conf" <<'PYTEST'
import shlex
import sys
from pathlib import Path
commands = [line.split("=", 1)[1] for line in Path(sys.argv[1]).read_text().splitlines()
            if line.startswith("ExecStart=") and line != "ExecStart="]
assert len(commands) == 1
args = shlex.split(commands[0])
assert args[0] == "/opt/mlx5-ovs/bin/ovs-vswitchd"
assert not any(arg.startswith("--unixctl") for arg in args), "HBN requires default PID-qualified socket"
assert "--pidfile=/run/openvswitch/ovs-vswitchd.pid" in args
PYTEST
