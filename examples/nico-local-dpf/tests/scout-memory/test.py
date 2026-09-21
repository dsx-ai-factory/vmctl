#!/usr/bin/env python3
# SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
# SPDX-License-Identifier: Apache-2.0
"""Keep the source-built Scout payload within the loader's /run budget."""
import importlib.util
from pathlib import Path
import re
from unittest.mock import patch

EXAMPLE = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location("render_stack", EXAMPLE / "render-stack.py")
renderer = importlib.util.module_from_spec(spec)
spec.loader.exec_module(renderer)

# Reproduced on the x86 loader: 1,906,978,816 bytes cannot fit in the
# 1,664,102,400-byte /run mount of an 8 GiB guest. Budget the mount at
# 20% of usable RAM, reserving 512 MiB for the kernel and 512 MiB in /run
# for other contents and payload growth. Do not require one exact VM size.
MIB = 1024 * 1024
SCOUT_BYTES = 1_906_978_816
HEADROOM_BYTES = 512 * MIB


def check_budget(memory_mib, description):
    run_budget = (memory_mib - 512) * MIB // 5
    assert run_budget >= SCOUT_BYTES + HEADROOM_BYTES, (
        f"{description}: {memory_mib} MiB RAM leaves only {run_budget} bytes "
        f"in the loader /run budget; Scout plus headroom needs "
        f"{SCOUT_BYTES + HEADROOM_BYTES} bytes"
    )


for arch in ("x86_64", "aarch64"):
    with patch.object(renderer.platform, "machine", return_value=arch):
        for count in (2, 8):
            stack = renderer.render(count)
            for number in range(1, count + 1):
                name = f"nico-local-dpf-host-{number}"
                check_budget(stack["vms"][name]["memory_mib"], f"{arch}/{name}")

recipe = (EXAMPLE / "host/Image.pkr.hcl").read_text()
match = re.search(r'vm_memory_mib\s*=\s*"(\d+)"', recipe)
assert match, "host image must declare its standalone memory budget"
check_budget(int(match[1]), "standalone host image")
print("Scout payload and headroom fit the standalone and rendered host memory budgets")
